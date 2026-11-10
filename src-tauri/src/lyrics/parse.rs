//! 歌词解析：LRC / 增强型 LRC / 网易云 YRC → 结构化行 + 逐字音节。
//!
//! 处理顺序与 TaskbarLyrics 的 `LyricPayloadParser` 对齐：
//! 1. 收集时间标签（一行可有多个标签，展开成多句）；
//! 2. 剥掉制作信息行（`作词：`、`编曲：` …）与开头的「歌名 - 歌手」头部行；
//! 3. 折叠连续空行（保留一个作为间奏）；
//! 4. 每句结束时间 = 下一句开始，末句用曲目时长兜底；
//! 5. 没有逐字时间的句子按文字宽度合成音节 —— 普通 LRC 也能有逐字推进。

use crate::lyrics::model::{LyricDocument, LyricFormat, LyricLine, LyricSyllable, LyricsTiming, RawLyrics};
use crate::lyrics::text::{char_width, collapse_spaces, normalize, text_width};

/// 末句不知道曲目时长时默认停留的时长。
const HOLD_MS: f64 = 6_000.0;
/// 合成音节时每句最长分配的时间（避免十几秒的间奏句被均匀切成一长串）。
const SYNTHETIC_MAX_SPAN_MS: f64 = 10_000.0;

/// 制作信息行的标签（`词：`、`制作人 :`、`Produced by:` …）。
const CREDIT_LABELS: [&str; 46] = [
    "作词", "作曲", "编曲", "词曲", "词", "曲", "制作人", "制作", "监制", "统筹", "企划", "策划",
    "宣发", "发行", "出品", "出品人", "原唱", "演唱", "混音", "母带", "录音", "配唱", "和声",
    "吉他", "贝斯", "鼓", "键盘", "弦乐", "人声", "音乐总监", "制作统筹", "混音师", "母带师",
    "录音师", "op", "sp", "lyrics", "composed", "arranged", "produced", "written", "mixed",
    "mastered", "program", "vocal", "guitar",
];

/// 纯音乐判定关键词。
const PURE_MUSIC_HINTS: [&str; 7] = [
    "纯音乐",
    "instrumental",
    "没有填词",
    "无歌词",
    "no lyrics",
    "请欣赏",
    "此歌曲为",
];

#[derive(Clone, Debug)]
struct RawLine {
    start_ms: f64,
    text: String,
    syllables: Vec<(f64, f64, String)>,
}

/// 解析来源载荷（LRC / YRC）。
pub fn parse_raw(raw: &RawLyrics, track_title: &str, duration_ms: f64) -> LyricDocument {
    if raw.pure_music {
        return pure_music_document(duration_ms);
    }

    match raw.format {
        LyricFormat::Lrc => parse_lrc(&raw.text, track_title, duration_ms),
        LyricFormat::Yrc => parse_yrc(&raw.text, track_title, duration_ms),
    }
}

/// 纯音乐占位：一句提示语，前端不再尝试高亮。
fn pure_music_document(duration_ms: f64) -> LyricDocument {
    let mut line = LyricLine::new(0.0, "纯音乐，请欣赏".to_string());
    line.end_ms = if duration_ms > 0.0 { duration_ms } else { HOLD_MS };
    LyricDocument {
        lines: vec![line],
        timing: LyricsTiming::None,
        pure_music: true,
    }
}

/// 解析 LRC（含增强型 `<mm:ss.xx>` 逐字标签）。
pub fn parse_lrc(text: &str, track_title: &str, duration_ms: f64) -> LyricDocument {
    let offset = parse_offset(text);
    let mut raws: Vec<RawLine> = Vec::new();

    for line in text.lines() {
        let bytes = line.as_bytes();
        let (stamps, used) = lrc_stamps(bytes);
        if stamps.is_empty() {
            continue;
        }

        let content = &line[used..];
        let (body, words) = parse_enhanced(content, stamps[0]);

        let body = body.trim();
        if body.is_empty() {
            let start = shift(stamps[0], offset);
            raws.push(RawLine {
                start_ms: start,
                text: String::new(),
                syllables: Vec::new(),
            });
            continue;
        }

        // 制作信息不是歌词：整行丢掉，连间奏占位都不留
        if is_credit_line(body) {
            continue;
        }

        let shifted: Vec<(f64, f64, String)> = if stamps.len() == 1 {
            words
                .into_iter()
                .map(|(start, end, text)| (shift(start, offset), shift(end, offset), text))
                .collect()
        } else {
            Vec::new()
        };

        for stamp in &stamps {
            raws.push(RawLine {
                start_ms: shift(*stamp, offset),
                text: body.to_string(),
                syllables: shifted.clone(),
            });
        }
    }

    finalize(raws, track_title, duration_ms, LyricsTiming::Line)
}

/// 解析网易云 YRC：`[行开始,行时长](字开始,字时长,0)字…`
pub fn parse_yrc(text: &str, track_title: &str, duration_ms: f64) -> LyricDocument {
    let mut raws: Vec<RawLine> = Vec::new();

    for line in text.lines() {
        let Some((line_start, _line_duration, rest)) = yrc_header(line) else {
            continue;
        };
        if rest.trim().is_empty() {
            raws.push(RawLine {
                start_ms: line_start,
                text: String::new(),
                syllables: Vec::new(),
            });
            continue;
        }

        let bytes = rest.as_bytes();
        let mut syllables: Vec<(f64, f64, String)> = Vec::new();
        let mut body = String::new();
        let mut cursor = 0usize;

        while cursor < bytes.len() {
            if bytes[cursor] != b'(' {
                break;
            }
            let Some(((word_start, word_duration), next)) = parse_word_group(bytes, cursor) else {
                break;
            };
            let text_start = next;
            let mut end = text_start;
            while end < bytes.len() && bytes[end] != b'(' {
                end += 1;
            }
            let word = rest[text_start..end].to_string();
            cursor = end;
            if word.is_empty() {
                continue;
            }
            body.push_str(&word);
            syllables.push((
                word_start,
                word_start + word_duration.max(1.0),
                word,
            ));
        }

        let body = collapse_spaces(&body);
        if body.is_empty() {
            continue;
        }

        // 少数来源给的是「相对行首」的词时间：整体平移到绝对时间
        if let Some(first) = syllables.first() {
            if first.0 + 500.0 < line_start {
                for syllable in &mut syllables {
                    syllable.0 += line_start;
                    syllable.1 += line_start;
                }
            }
        }

        raws.push(RawLine {
            start_ms: line_start,
            text: body,
            syllables,
        });
    }

    finalize(raws, track_title, duration_ms, LyricsTiming::Word)
}

fn finalize(
    mut raws: Vec<RawLine>,
    track_title: &str,
    duration_ms: f64,
    fallback_timing: LyricsTiming,
) -> LyricDocument {
    raws.sort_by(|left, right| left.start_ms.partial_cmp(&right.start_ms).unwrap_or(std::cmp::Ordering::Equal));

    // 折叠连续空行（保留一个作为间奏标记），去掉首尾空行
    let mut lines: Vec<LyricLine> = Vec::with_capacity(raws.len());
    for raw in raws {
        let blank = raw.text.is_empty();
        let previous_blank = lines.last().map(|line| line.text.is_empty()).unwrap_or(true);
        if blank && previous_blank {
            continue;
        }

        let mut line = LyricLine::new(raw.start_ms, raw.text);
        line.interlude = blank;
        line.syllables = raw
            .syllables
            .into_iter()
            .filter(|(start, end, text)| !text.trim().is_empty() && end > start)
            .map(|(start, end, text)| LyricSyllable {
                text,
                start_ms: start,
                end_ms: end,
                synthetic: false,
            })
            .collect();
        lines.push(line);
    }

    while lines.last().map(|line| line.text.is_empty()).unwrap_or(false) {
        lines.pop();
    }

    if lines.is_empty() {
        return LyricDocument::default();
    }

    // QQ / 网易云的歌词常在 0 秒处放一行「歌名 - 歌手」：它不是歌词，去掉
    if let Some(first) = lines.first() {
        if !first.text.is_empty() && is_header_line(&first.text, track_title) {
            lines.remove(0);
        }
    }

    if lines.is_empty() {
        return LyricDocument::default();
    }

    // 纯音乐：只有一两句提示语
    if is_pure_music_document(&lines) {
        let end = if duration_ms > 0.0 { duration_ms } else { HOLD_MS };
        let mut line = LyricLine::new(0.0, "纯音乐，请欣赏".to_string());
        line.end_ms = end;
        return LyricDocument {
            lines: vec![line],
            timing: LyricsTiming::None,
            pure_music: true,
        };
    }

    // 每句结束时间 = 下一句开始；末句用曲目时长 / 音节兜底
    let count = lines.len();
    for index in 0..count {
        let next_start = lines.get(index + 1).map(|line| line.start_ms);
        let line = &mut lines[index];
        line.end_ms = next_start.unwrap_or_else(|| last_line_end(line, duration_ms));
    }

    for line in &mut lines {
        if line.text.is_empty() {
            line.syllables.clear();
            continue;
        }
        if line.syllables.is_empty() {
            synthesize_syllables(line);
        } else {
            clamp_syllables(line);
        }
    }

    let has_real_words = {
        let mut found = false;
        for line in &lines {
            if line.syllables.iter().any(|syllable| !syllable.synthetic) {
                found = true;
                break;
            }
        }
        found
    };

    LyricDocument {
        lines,
        timing: if has_real_words {
            LyricsTiming::Word
        } else {
            fallback_timing
        },
        pure_music: false,
    }
}

fn last_line_end(line: &LyricLine, duration_ms: f64) -> f64 {
    if duration_ms > line.start_ms {
        return duration_ms;
    }
    if let Some(last) = line.syllables.last() {
        if last.end_ms > line.start_ms {
            return last.end_ms;
        }
    }
    line.start_ms + HOLD_MS
}

fn clamp_syllables(line: &mut LyricLine) {
    let start = line.start_ms;
    let end = line.end_ms.max(start + 1.0);
    let mut kept: Vec<LyricSyllable> = Vec::with_capacity(line.syllables.len());

    for mut syllable in std::mem::take(&mut line.syllables) {
        if syllable.text.trim().is_empty() {
            continue;
        }
        syllable.start_ms = syllable.start_ms.max(start);
        syllable.end_ms = syllable.end_ms.min(end);
        if syllable.end_ms <= syllable.start_ms {
            syllable.end_ms = syllable.start_ms + 1.0;
        }
        kept.push(syllable);
    }

    line.syllables = kept;
}

/// 没有逐字时间的句子：按「文字宽度」把整句时间均摊到词 / 字上。
fn synthesize_syllables(line: &mut LyricLine) {
    let start = line.start_ms;
    let end = line.end_ms;
    if end <= start {
        return;
    }

    let span = (end - start).min(SYNTHETIC_MAX_SPAN_MS);
    let tokens = tokenize(&line.text);
    if tokens.is_empty() {
        return;
    }

    let total: f64 = tokens.iter().map(|token| text_width(token)).sum();
    if total <= 0.0 {
        return;
    }

    let mut cursor = start;
    let mut syllables = Vec::with_capacity(tokens.len());
    for token in tokens {
        let duration = span * (text_width(&token) / total);
        syllables.push(LyricSyllable {
            text: token,
            start_ms: cursor,
            end_ms: cursor + duration,
            synthetic: true,
        });
        cursor += duration;
    }

    line.syllables = syllables;
}

/// 切成「词」：汉字 / 假名 / 韩文按单字，拉丁字母按单词。
fn tokenize(text: &str) -> Vec<String> {
    let mut out: Vec<String> = Vec::new();
    let mut buffer = String::new();

    for ch in text.chars() {
        if ch.is_whitespace() {
            if !buffer.is_empty() {
                out.push(std::mem::take(&mut buffer));
            }
            continue;
        }

        if char_width(ch) >= 1.0 {
            if !buffer.is_empty() {
                out.push(std::mem::take(&mut buffer));
            }
            out.push(ch.to_string());
        } else {
            buffer.push(ch);
        }
    }

    if !buffer.is_empty() {
        out.push(buffer);
    }

    out
}

/// 是否是歌词开头的「头部信息行」：形如 `歌名 - 歌手`、`歌名 (English Title)`。
fn is_header_line(text: &str, track_title: &str) -> bool {
    let want = normalize(track_title);
    if want.is_empty() {
        return false;
    }

    let got = normalize(text);
    if !got.starts_with(&want) || got.len() <= want.len() {
        return false;
    }

    text.contains('-') || text.contains('–') || text.contains('—') || text.contains('(') || text.contains('（') || text.contains('[')
}

fn is_credit_line(text: &str) -> bool {
    let Some(index) = text
        .char_indices()
        .find(|(_, ch)| *ch == ':' || *ch == '：')
        .map(|(index, _)| index)
    else {
        return false;
    };

    let label = text[..index].trim().to_lowercase();
    if label.is_empty() || label.chars().count() > 12 {
        return false;
    }

    CREDIT_LABELS.iter().any(|known| label == *known)
        || CREDIT_LABELS.iter().any(|known| label.ends_with(known))
}

fn is_pure_music_document(lines: &[LyricLine]) -> bool {
    let meaningful: Vec<&LyricLine> = lines.iter().filter(|line| !line.text.is_empty()).collect();
    if meaningful.is_empty() {
        return false;
    }
    if meaningful.len() > 2 {
        return false;
    }

    meaningful.iter().all(|line| {
        let lower = line.text.to_lowercase();
        PURE_MUSIC_HINTS.iter().any(|hint| lower.contains(hint))
    })
}

/// 解析 `[offset:±ms]`：正值让歌词整体提前。
fn parse_offset(text: &str) -> f64 {
    let lower = text.to_lowercase();
    let mut from = 0usize;

    while let Some(index) = lower[from..].find("[offset:") {
        let start = from + index + "[offset:".len();
        let Some(end) = lower[start..].find(']') else {
            break;
        };
        let value = lower[start..start + end].trim();
        if let Ok(offset) = value.parse::<f64>() {
            if offset.is_finite() {
                return offset;
            }
        }
        from = start;
    }

    0.0
}

fn shift(value: f64, offset: f64) -> f64 {
    (value - offset).max(0.0)
}

/// 收集一行开头的连续时间标签，返回（毫秒列表, 正文起点）。
fn lrc_stamps(bytes: &[u8]) -> (Vec<f64>, usize) {
    let mut stamps = Vec::new();
    let mut cursor = 0usize;

    loop {
        while cursor < bytes.len() && (bytes[cursor] == b' ' || bytes[cursor] == b'\t') {
            cursor += 1;
        }
        match parse_stamp(bytes, cursor, b'[', b']') {
            Some((millis, next)) => {
                stamps.push(millis);
                cursor = next;
            }
            None => break,
        }
    }

    (stamps, cursor)
}

/// 解析时间标签：`[mm:ss]`、`[mm:ss.xx]`、`[mm:ss:xxx]`、`<mm:ss.xx>`。
fn parse_stamp(bytes: &[u8], start: usize, open: u8, close: u8) -> Option<(f64, usize)> {
    if bytes.get(start).copied() != Some(open) {
        return None;
    }

    let (minutes, mut cursor) = parse_number(bytes, start + 1)?;
    if bytes.get(cursor).copied() != Some(b':') {
        return None;
    }
    let (seconds, next) = parse_number(bytes, cursor + 1)?;
    cursor = next;

    let mut millis = 0.0;
    if matches!(bytes.get(cursor), Some(b'.') | Some(b':')) {
        cursor += 1;
        let fraction_start = cursor;
        let (fraction, next) = parse_number(bytes, cursor)?;
        let digits = next - fraction_start;
        cursor = next;
        millis = if digits <= 3 {
            fraction as f64 * 10f64.powi(3 - digits as i32)
        } else {
            fraction as f64 / 10f64.powi((digits - 3) as i32)
        };
    }

    if bytes.get(cursor).copied() != Some(close) {
        return None;
    }

    let total = minutes as f64 * 60_000.0 + seconds as f64 * 1000.0 + millis;
    Some((total, cursor + 1))
}

fn parse_number(bytes: &[u8], start: usize) -> Option<(u64, usize)> {
    let mut cursor = start;
    while cursor < bytes.len() && bytes[cursor].is_ascii_digit() {
        cursor += 1;
    }
    if cursor == start {
        return None;
    }
    let value = std::str::from_utf8(&bytes[start..cursor]).ok()?.parse::<u64>().ok()?;
    Some((value, cursor))
}

/// 增强型 LRC：正文里的 `<mm:ss.xx>` 片段时间。
///
/// `base_ms` 是第一段时间标签：第一个 `<` 之前若还有文字，算作从这一行开头唱起。
fn parse_enhanced(content: &str, base_ms: f64) -> (String, Vec<(f64, f64, String)>) {
    if !content.contains('<') {
        return (content.trim().to_string(), Vec::new());
    }

    let bytes = content.as_bytes();
    let mut chunks: Vec<(f64, String)> = Vec::new();
    let mut current = base_ms;
    let mut text_start = 0usize;
    let mut cursor = 0usize;
    let mut found = false;

    while cursor < bytes.len() {
        if bytes[cursor] == b'<' {
            if let Some((millis, next)) = parse_stamp(bytes, cursor, b'<', b'>') {
                found = true;
                let piece = &content[text_start..cursor];
                if !piece.trim().is_empty() {
                    chunks.push((current, piece.to_string()));
                }
                current = millis;
                cursor = next;
                text_start = next;
                continue;
            }
        }
        cursor += 1;
    }

    if !found {
        return (content.trim().to_string(), Vec::new());
    }

    let tail = &content[text_start..];
    if !tail.trim().is_empty() {
        chunks.push((current, tail.to_string()));
    }

    if chunks.is_empty() {
        return (content.trim().to_string(), Vec::new());
    }

    let body = collapse_spaces(&chunks.iter().map(|(_, text)| text.as_str()).collect::<String>());
    if body.is_empty() {
        return (String::new(), Vec::new());
    }

    let mut syllables = Vec::with_capacity(chunks.len());
    for index in 0..chunks.len() {
        let (start, text) = &chunks[index];
        let end = chunks
            .get(index + 1)
            .map(|(next, _)| *next)
            .unwrap_or(*start + 1_000.0);
        syllables.push((*start, end.max(*start + 1.0), text.trim().to_string()));
    }

    (body, syllables)
}

/// `[行开始,行时长]` 头部。
fn yrc_header(line: &str) -> Option<(f64, f64, String)> {
    let bytes = line.as_bytes();
    if bytes.first().copied() != Some(b'[') {
        return None;
    }
    let (start, cursor) = parse_number(bytes, 1)?;
    if bytes.get(cursor).copied() != Some(b',') {
        return None;
    }
    let (duration, cursor) = parse_number(bytes, cursor + 1)?;
    if bytes.get(cursor).copied() != Some(b']') {
        return None;
    }
    Some((start as f64, duration as f64, line[cursor + 1..].to_string()))
}

/// `(字开始,字时长,0)` 分组。
fn parse_word_group(bytes: &[u8], start: usize) -> Option<((f64, f64), usize)> {
    if bytes.get(start).copied() != Some(b'(') {
        return None;
    }
    let (word_start, cursor) = parse_number(bytes, start + 1)?;
    if bytes.get(cursor).copied() != Some(b',') {
        return None;
    }
    let (word_duration, mut cursor) = parse_number(bytes, cursor + 1)?;
    if bytes.get(cursor).copied() == Some(b',') {
        if let Some((_, next)) = parse_number(bytes, cursor + 1) {
            cursor = next;
        }
    }
    if bytes.get(cursor).copied() != Some(b')') {
        return None;
    }
    Some(((word_start as f64, word_duration as f64), cursor + 1))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_basic_lrc_with_credits_and_header() {
        let text = "\
[ti:夜曲]
[offset:0]
[00:00.00]夜曲 - 周杰伦
[00:00.50]作词：方文山
[00:01.00]一群嗜血的蚂蚁
[00:05.00]
[00:05.00]
[00:09.00]被腐肉所吸引";
        let doc = parse_lrc(text, "夜曲", 200_000.0);

        assert_eq!(doc.lines.len(), 3);
        assert_eq!(doc.lines[0].text, "一群嗜血的蚂蚁");
        assert_eq!(doc.lines[1].text, "");
        assert!(doc.lines[1].interlude);
        assert_eq!(doc.lines[2].text, "被腐肉所吸引");
        // 每句都合成出逐字音节
        assert!(doc.lines[0].syllables.len() >= 5);
        assert!(doc.lines[0].syllables.iter().all(|s| s.synthetic));
        // 末句结束时间用曲目时长兜底
        assert_eq!(doc.lines[2].end_ms, 200_000.0);
    }

    #[test]
    fn parses_enhanced_lrc_words() {
        let text = "[00:01.00]<00:01.00>Hello <00:01.60>world";
        let doc = parse_lrc(text, "", 0.0);

        assert_eq!(doc.lines.len(), 1);
        assert_eq!(doc.lines[0].text, "Hello world");
        assert_eq!(doc.timing, LyricsTiming::Word);
        assert_eq!(doc.lines[0].syllables.len(), 2);
        assert_eq!(doc.lines[0].syllables[0].text, "Hello");
        assert!((doc.lines[0].syllables[1].start_ms - 1_600.0).abs() < 0.1);
    }

    #[test]
    fn parses_yrc_with_words() {
        let text = "[1000,2000](1000,500,0)你(1500,500,0)好\n[3000,2000](3000,1000,0)再(4000,1000,0)见";
        let doc = parse_yrc(text, "", 10_000.0);

        assert_eq!(doc.lines.len(), 2);
        assert_eq!(doc.lines[0].text, "你好");
        assert_eq!(doc.timing, LyricsTiming::Word);
        assert_eq!(doc.lines[0].syllables.len(), 2);
        assert_eq!(doc.lines[1].end_ms, 10_000.0);
    }

    #[test]
    fn respects_offset_tag() {
        // offset 为正 → 歌词整体提前
        let doc = parse_lrc("[offset:500]\n[00:10.00]一句", "", 0.0);
        assert!((doc.lines[0].start_ms - 9_500.0).abs() < 0.1);
    }

    #[test]
    fn detects_pure_music() {
        let doc = parse_lrc("[00:00.00]纯音乐，请欣赏", "", 120_000.0);
        assert!(doc.pure_music);
        assert_eq!(doc.lines.len(), 1);
    }
}
