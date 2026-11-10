/**
 * 歌词时间轴引擎：后端已经给出结构化行 / 音节，这里只负责「此时此刻该显示哪一句、
 * 这一句唱到哪」。
 *
 * 能力对齐 TaskbarLyrics 的 `LyricDisplayFrame`：
 * - 行定位用二分查找，首句之前返回 -1；
 * - 句内进度优先按音节推进（真逐字 / 合成逐字都能用），没有音节时退回线性插值；
 * - 音节权重按「视觉宽度」算：汉字 1、拉丁 0.55，于是中文逐字与英文按词都能对齐；
 * - 曲目时长晚到时会重算末句结束时间（`retimeLyrics`）。
 */

import type { LyricLine } from "../common/types";

/** 末句不知道曲目时长时默认停留的时间。 */
const HOLD_MS = 6_000;

/** 汉字 / 全角 / 假名 / 韩文按整宽算，其余按半宽。 */
const WIDE_CHAR = /[\u2e80-\u9fff\uac00-\ud7af\uf900-\ufaff\ufe30-\ufe4f\uff00-\uffef]/;

/** 给定播放位置，返回应当显示的歌词行下标；首句之前返回 -1。 */
export function activeLineIndex(lines: readonly LyricLine[], positionMs: number): number {
  let low = 0;
  let high = lines.length - 1;
  let found = -1;

  while (low <= high) {
    const middle = (low + high) >> 1;
    if (lines[middle].StartMs <= positionMs) {
      found = middle;
      low = middle + 1;
    } else {
      high = middle - 1;
    }
  }

  return found;
}

/**
 * 句内进度（0~1）：当前句还没开始时为 0，唱完后为 1。
 *
 * `useSyllables` 为 true 且句内有音节时按音节推进（更接近逐字高亮），
 * 否则在整句时长内线性插值。
 */
export function lineProgress(
  line: LyricLine | undefined,
  positionMs: number,
  useSyllables = true,
): number {
  if (!line) return 0;

  const span = line.EndMs - line.StartMs;
  if (span <= 0) return 1;

  const ratio = (positionMs - line.StartMs) / span;
  if (ratio <= 0) return 0;
  if (ratio >= 1) return 1;

  const syllables = line.Syllables;
  if (!useSyllables || syllables.length === 0) return ratio;

  let total = 0;
  for (const syllable of syllables) total += syllableWeight(syllable.Text);
  if (total <= 0) return ratio;

  let done = 0;
  for (const syllable of syllables) {
    const weight = syllableWeight(syllable.Text);
    if (positionMs >= syllable.EndMs) {
      done += weight;
      continue;
    }
    if (positionMs <= syllable.StartMs) break;

    const syllableSpan = syllable.EndMs - syllable.StartMs;
    if (syllableSpan > 0) {
      done += weight * ((positionMs - syllable.StartMs) / syllableSpan);
    }
    break;
  }

  return clamp01(done / total);
}

/** 界面展示用文本：空句（间奏 / 纯音乐占位）显示音符。 */
export function displayText(line: LyricLine | null | undefined): string {
  if (!line) return "";
  return line.Text.length > 0 ? line.Text : "♪";
}

/**
 * 曲目时长可能晚于歌词到达：时长一确定就把最后一句的结束时间拉伸过去。
 */
export function retimeLyrics(lines: LyricLine[], durationMs: number): void {
  const last = lines[lines.length - 1];
  if (!last) return;

  const end =
    durationMs > last.StartMs
      ? durationMs
      : Math.max(last.StartMs + HOLD_MS, lastSyllableEnd(last));

  last.EndMs = end;

  const syllables = last.Syllables;
  if (syllables.length > 0) {
    syllables[syllables.length - 1].EndMs = end;
  }
}

/** 音节文本的视觉宽度权重。 */
function syllableWeight(text: string): number {
  let weight = 0;
  for (const char of text) {
    if (/\s/.test(char)) {
      weight += 0.35;
      continue;
    }
    weight += WIDE_CHAR.test(char) ? 1 : 0.55;
  }
  return weight;
}

function lastSyllableEnd(line: LyricLine): number {
  const last = line.Syllables[line.Syllables.length - 1];
  return last ? last.EndMs : 0;
}

function clamp01(value: number): number {
  if (!Number.isFinite(value)) return 0;
  return Math.min(1, Math.max(0, value));
}
