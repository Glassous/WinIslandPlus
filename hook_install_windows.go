package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type hookTarget struct {
	ID       string
	Label    string
	Path     string
	Mode     string // "settings" (nested hooks) | "cursor" (version:1 hooks) | "agy" (named group)
	Note     string
	CanAllow bool
}

func hookTargets() []hookTarget {
	home := os.Getenv("USERPROFILE")
	claudeHome := os.Getenv("CLAUDE_CONFIG_DIR")
	if claudeHome == "" {
		claudeHome = filepath.Join(home, ".claude")
	}
	codexHome := os.Getenv("CODEX_HOME")
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	return []hookTarget{
		{ID: sourceClaude, Label: "Claude Code", Path: filepath.Join(claudeHome, "settings.json"), Mode: "settings", Note: "支持岛内允许/拒绝与事件提醒", CanAllow: true},
		{ID: sourceCodex, Label: "Codex", Path: filepath.Join(codexHome, "hooks.json"), Mode: "settings", Note: "接入后需在 Codex 内运行 /hooks 确认一次", CanAllow: true},
		{ID: sourceGrok, Label: "Cursor (Grok Build)", Path: filepath.Join(home, ".cursor", "hooks.json"), Mode: "cursor", Note: "支持命令执行前允许/拒绝", CanAllow: true},
		{ID: sourceQoder, Label: "Qoder CN", Path: filepath.Join(home, ".qoder-cn", "settings.json"), Mode: "settings", Note: "支持岛内允许/拒绝与完成提醒", CanAllow: true},
		{ID: sourceCodeBuddy, Label: "WorkBuddy Code CN", Path: filepath.Join(home, ".codebuddy", "settings.json"), Mode: "settings", Note: "支持岛内允许/拒绝与完成提醒", CanAllow: true},
		{ID: sourceAntigravity, Label: "Antigravity", Path: filepath.Join(home, ".gemini", "config", "hooks.json"), Mode: "agy", Note: "仅实时状态与提醒（不替代原生弹窗）", CanAllow: false},
	}
}

func hookRelayCommand(exe, source, event string) string {
	return fmt.Sprintf(`"%s" --hook-relay --source %s --event %s`, exe, source, event)
}

func isHookInstalled(t hookTarget) bool {
	data, err := os.ReadFile(t.Path)
	if err != nil {
		return false
	}
	return strings.Contains(string(data), "--hook-relay --source "+t.ID)
}

func readMapJSON(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func backupOnce(path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	bak := path + ".winisland.bak"
	if _, err := os.Stat(bak); os.IsNotExist(err) {
		_ = os.WriteFile(bak, data, 0600)
	}
}

func entryHasMarker(v any, marker string) bool {
	b, _ := json.Marshal(v)
	return strings.Contains(string(b), marker)
}

func stripTaggedHooks(hooksMap map[string]any, marker string) {
	for ev, raw := range hooksMap {
		arr, ok := raw.([]any)
		if !ok {
			continue
		}
		var kept []any
		for _, item := range arr {
			if !entryHasMarker(item, marker) {
				kept = append(kept, item)
			}
		}
		if len(kept) == 0 {
			delete(hooksMap, ev)
		} else {
			hooksMap[ev] = kept
		}
	}
}

func installHookTarget(t hookTarget) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return installHookTargetWithExe(t, exe)
}

func installHookTargetWithExe(t hookTarget, exe string) error {
	rootObj, err := readMapJSON(t.Path)
	if err != nil {
		return err
	}
	backupOnce(t.Path)
	marker := "--hook-relay --source " + t.ID

	switch t.Mode {
	case "agy":
		grp, _ := rootObj["winislandplus"].(map[string]any)
		if grp == nil {
			grp = map[string]any{}
		}
		for _, ev := range []string{"PreToolUse", "PostToolUse", "Stop"} {
			grp[ev] = []any{map[string]any{
				"hooks": []any{map[string]any{
					"type":    "command",
					"command": hookRelayCommand(exe, t.ID, ev),
				}},
			}}
		}
		rootObj["winislandplus"] = grp

	case "cursor":
		rootObj["version"] = 1
		hooksMap, _ := rootObj["hooks"].(map[string]any)
		if hooksMap == nil {
			hooksMap = map[string]any{}
		}
		stripTaggedHooks(hooksMap, marker)
		for _, ev := range []string{"beforeShellExecution", "beforeSubmitPrompt", "stop"} {
			arr, _ := hooksMap[ev].([]any)
			arr = append(arr, map[string]any{
				"command": hookRelayCommand(exe, t.ID, ev),
			})
			hooksMap[ev] = arr
		}
		rootObj["hooks"] = hooksMap

	default: // "settings"
		hooksMap, _ := rootObj["hooks"].(map[string]any)
		if hooksMap == nil {
			hooksMap = map[string]any{}
		}
		stripTaggedHooks(hooksMap, marker)
		events := []string{"PreToolUse", "PostToolUse", "Stop", "Notification"}
		if t.CanAllow {
			events = append([]string{"PermissionRequest"}, events...)
		}
		for _, ev := range events {
			arr, _ := hooksMap[ev].([]any)
			item := map[string]any{
				"hooks": []any{map[string]any{
					"type":    "command",
					"command": hookRelayCommand(exe, t.ID, ev),
					"timeout": 125,
				}},
			}
			if ev == "PermissionRequest" || ev == "PreToolUse" || ev == "PostToolUse" {
				item["matcher"] = ""
			}
			arr = append(arr, item)
			hooksMap[ev] = arr
		}
		rootObj["hooks"] = hooksMap
	}
	return atomicSave(t.Path, rootObj)
}

func uninstallHookTarget(t hookTarget) error {
	rootObj, err := readMapJSON(t.Path)
	if err != nil {
		return err
	}
	marker := "--hook-relay --source " + t.ID
	switch t.Mode {
	case "agy":
		delete(rootObj, "winislandplus")
	default:
		if hooksMap, ok := rootObj["hooks"].(map[string]any); ok {
			stripTaggedHooks(hooksMap, marker)
			if len(hooksMap) == 0 {
				delete(rootObj, "hooks")
			}
		}
	}
	return atomicSave(t.Path, rootObj)
}
