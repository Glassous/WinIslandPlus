//! 本地歌词文件兜底：`%LOCALAPPDATA%\WinIslandPlus\lyrics`。
//!
//! - 文件名里包含曲名即算命中，同时包含歌手 / 文件名恰好等于曲名时优先；
//! - `.lrc` / `.txt` 按 LRC 解析，`.yrc` 按逐字格式解析；
//! - 编码由 [`crate::lyrics::decode::decode_bytes`] 按 BOM / UTF-8 / GB18030 嗅探；
//! - `.trans.lrc` / `.zh.lrc` / `.cn.lrc` 这类译文文件不当作正文候选人。

use std::fs;
use std::path::{Path, PathBuf};

use crate::lyrics::decode::decode_bytes;
use crate::lyrics::model::{LyricFormat, LyricsProvider, RawLyrics, ResolvedLyrics, TrackQuery};
use crate::lyrics::parse::parse_raw;
use crate::lyrics::text::{clean_title, normalize};

const EXTENSIONS: [&str; 3] = ["lrc", "txt", "yrc"];
const TRANSLATION_SUFFIXES: [&str; 3] = ["trans", "zh", "cn"];

/// 本地歌词目录（与日志目录同级）。
pub fn dir() -> PathBuf {
    crate::log::root_dir().join("lyrics")
}

pub fn resolve(track: &TrackQuery) -> Option<ResolvedLyrics> {
    let want_title = normalize(&clean_title(&track.title));
    if want_title.is_empty() {
        return None;
    }
    let want_artist = normalize(&track.artist);

    let mut best: Option<(i32, PathBuf)> = None;
    for entry in fs::read_dir(dir()).ok()?.flatten() {
        let path = entry.path();
        if !path.is_file() {
            continue;
        }

        let extension = extension_of(&path);
        if !EXTENSIONS.contains(&extension.as_str()) {
            continue;
        }

        let stem = path
            .file_stem()
            .and_then(|value| value.to_str())
            .unwrap_or("");
        // 翻译轨不是正文候选
        if TRANSLATION_SUFFIXES.iter().any(|suffix| {
            stem.to_lowercase().ends_with(&format!(".{suffix}"))
                || stem.to_lowercase().ends_with(&format!("_{suffix}"))
        }) {
            continue;
        }

        let haystack = normalize(&clean_title(stem));
        // 双向包含：文件名里带曲名，或曲名里带文件名（文件名取短标题的情况）。
        // 反向匹配要求文件名至少两个字，否则 `1.lrc` 这种会把所有带 1 的曲名都收进来。
        let reverse_ok = haystack.chars().count() >= 2 && want_title.contains(&haystack);
        if !haystack.contains(&want_title) && !reverse_ok {
            continue;
        }

        let mut score = 90;
        if extension == "lrc" || extension == "yrc" {
            score += 2;
        }
        if !want_artist.is_empty() && haystack.contains(&want_artist) {
            score += 5;
        }
        if haystack == want_title {
            score += 6;
        }

        match &best {
            Some((best_score, _)) if *best_score >= score => {}
            _ => best = Some((score, path)),
        }
    }

    let (score, path) = best?;
    let bytes = fs::read(&path).ok()?;
    if bytes.is_empty() {
        return None;
    }

    let format = if extension_of(&path) == "yrc" {
        LyricFormat::Yrc
    } else {
        LyricFormat::Lrc
    };

    let raw = RawLyrics {
        format,
        text: decode_bytes(&bytes),
        pure_music: false,
    };
    let doc = parse_raw(&raw, &track.title, track.duration_ms);
    if doc.is_empty() {
        return None;
    }

    Some(ResolvedLyrics {
        provider: LyricsProvider::Local,
        doc,
        score: score as f64,
        matched_title: path
            .file_stem()
            .and_then(|value| value.to_str())
            .unwrap_or("")
            .to_string(),
        matched_artist: String::new(),
    })
}

fn extension_of(path: &Path) -> String {
    path.extension()
        .and_then(|value| value.to_str())
        .map(|value| value.to_ascii_lowercase())
        .unwrap_or_default()
}
