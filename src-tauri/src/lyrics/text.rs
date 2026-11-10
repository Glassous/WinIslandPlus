//! 文本归一、清洗与相似度：曲名 / 歌手的检索变体与身份打分都集中在这里。
//!
//! 规则来源是 TaskbarLyrics 的 `LyricMatcher` / `LyricSearchPlanner`：
//! - 检索用「干净曲名」，比较时保留版本标记（Live / Remix 不能混为一谈）；
//! - 相似度用双字组 Dice + Jaro-Winkler 取高者，对中文标题比编辑距离稳；
//! - 歌手是拉丁 / 中日韩两种文字系统时视为「证据缺失」，并把总分封顶，
//!   避免「同名不同歌手的翻唱」被跨语种别名压过。

use crate::lyrics::model::{Candidate, QueryVariant, TrackQuery};

/// 曲名 / 歌手里的「修饰词」：带这些字样的括号段、破折号尾巴一律剥掉再搜。
const DECORATIONS: [&str; 46] = [
    "live",
    "remaster",
    "remastered",
    "version",
    "mix",
    "remix",
    "edit",
    "demo",
    "cover",
    "instrumental",
    "karaoke",
    "acoustic",
    "session",
    "deluxe",
    "mono",
    "stereo",
    "hq",
    "hires",
    "hi-res",
    "mv",
    "official",
    "audio",
    "lyric",
    "visualizer",
    "radio",
    "extended",
    "sped up",
    "slowed",
    "nightcore",
    "feat",
    "ft.",
    "featuring",
    "prod",
    "现场",
    "演唱会",
    "伴奏",
    "纯音乐",
    "翻唱",
    "女声",
    "男声",
    "高音质",
    "无损",
    "完整版",
    "片段",
    "铃声",
    "原唱",
];

/// 版本冲突关键词：两边「有 / 无」不一致就不认（现场版配专辑版会把整首歌顶偏）。
const VERSION_MARKERS: [&str; 16] = [
    "live",
    "remix",
    "acoustic",
    "demo",
    "instrumental",
    "karaoke",
    "cover",
    "现场",
    "演唱会",
    "伴奏",
    "翻唱",
    "纯音乐",
    "抖音",
    "铃声",
    "加速",
    "降速",
];

/// 准入阈值：低于它认为「不是同一首歌」。
pub const ADMIT_SCORE: f64 = 72.0;
/// 高置信阈值：达到它就不再等其他来源，直接采用（TaskbarLyrics 的 95 分早退）。
pub const EARLY_ACCEPT_SCORE: f64 = 92.0;
/// 时长硬门槛：两边时长都已知且差这么多，就认为不是同一版本（现场版 / 剪辑版）。
const MAX_DURATION_DIFF_MS: f64 = 25_000.0;
/// 歌手明显对不上（翻唱 / 同名不同人）的分数折减。
const ARTIST_MISMATCH_PENALTY: f64 = 0.82;
/// 歌手相似度低于它视为「明显对不上」。
const ARTIST_MISMATCH_SCORE: f64 = 55.0;
/// 歌手相似度低于它视为「不是同一个人」，直接不认。
const ARTIST_REJECT_SCORE: f64 = 30.0;

/// 只留字母数字（含汉字）并转小写，忽略空格、括号、连字符等。
pub fn normalize(input: &str) -> String {
    input
        .chars()
        .filter(|ch| ch.is_alphanumeric())
        .flat_map(|ch| ch.to_lowercase())
        .collect()
}

/// 折叠连续空白，去掉首尾空白。
pub fn collapse_spaces(text: &str) -> String {
    let mut out = String::with_capacity(text.len());
    let mut last_space = false;
    for ch in text.chars() {
        if ch.is_whitespace() {
            if !last_space && !out.is_empty() {
                out.push(' ');
            }
            last_space = true;
        } else {
            out.push(ch);
            last_space = false;
        }
    }
    out.trim_end().to_string()
}

/// 剥掉曲名 / 歌手里的修饰段：
/// 括号里是 `(Live)` / `(Remastered 2011)` / `【高音质】` 这类信息就整段丢弃，
/// 括号外残留的 `feat. xxx` 尾巴也一并截掉。
pub fn clean_title(title: &str) -> String {
    let mut out = String::with_capacity(title.len());
    let mut chars = title.chars().peekable();

    while let Some(ch) = chars.next() {
        let close = match ch {
            '(' => Some(')'),
            '（' => Some('）'),
            '[' => Some(']'),
            '【' => Some('】'),
            '〔' => Some('〕'),
            _ => None,
        };

        let Some(close) = close else {
            out.push(ch);
            continue;
        };

        let mut inner = String::new();
        let mut closed = false;
        for next in chars.by_ref() {
            if next == close {
                closed = true;
                break;
            }
            inner.push(next);
        }

        if !closed {
            // 括号没闭合：原样保留，别把后半句吃掉
            out.push(ch);
            out.push_str(&inner);
            break;
        }

        if is_decoration(&inner) {
            continue;
        }

        out.push(ch);
        out.push_str(&inner);
        out.push(close);
    }

    let text = truncate_at_feat(&out);
    collapse_spaces(&text)
}

/// 去掉所有括号段（检索用的「放宽曲名」）。
pub fn strip_brackets(title: &str) -> String {
    let mut out = String::with_capacity(title.len());
    let mut depth = 0usize;
    for ch in title.chars() {
        match ch {
            '(' | '（' | '[' | '【' | '〔' => depth += 1,
            ')' | '）' | ']' | '】' | '〕' => depth = depth.saturating_sub(1),
            _ if depth > 0 => {}
            _ => out.push(ch),
        }
    }
    collapse_spaces(&out)
}

/// 去掉「 - Live」「 - Remix」这类破折号版本尾巴。
pub fn strip_version_suffix(title: &str) -> String {
    let lower = title.to_lowercase();
    for separator in [" - ", " – ", " — ", "-"] {
        if let Some(index) = lower.rfind(separator) {
            let tail = lower[index + separator.len()..].trim();
            if !tail.is_empty() && VERSION_MARKERS.iter().any(|marker| tail.contains(marker)) {
                let cut = trim_at_char_boundary(title, index);
                return collapse_spaces(cut);
            }
        }
    }
    collapse_spaces(title)
}

fn truncate_at_feat(text: &str) -> String {
    let lower = text.to_lowercase();
    let markers = [" feat. ", " feat ", " ft. ", " ft ", " featuring "];
    if let Some(index) = markers.iter().filter_map(|marker| lower.find(marker)).min() {
        return trim_at_char_boundary(text, index).to_string();
    }
    text.to_string()
}

/// 按字节位置截断到最近的字符边界（小写转换可能改变字节长度，不能直接切片）。
fn trim_at_char_boundary(text: &str, index: usize) -> &str {
    let mut end = index.min(text.len());
    while end > 0 && !text.is_char_boundary(end) {
        end -= 1;
    }
    text[..end].trim()
}

/// 括号内容是否是「修饰」：命中修饰词、纯数字（年份 / 编号）、或以 feat 开头。
fn is_decoration(inner: &str) -> bool {
    let text = inner.trim();
    if text.is_empty() {
        return true;
    }
    if text.chars().all(|ch| ch.is_ascii_digit()) {
        return true;
    }

    let lower = text.to_lowercase();
    if lower.starts_with("feat") || lower.starts_with("ft.") || lower.starts_with("with ") {
        return true;
    }

    DECORATIONS.iter().any(|keyword| {
        if keyword.is_ascii() {
            // 英文修饰词要求成词匹配，否则 "(Discovery)" 会被 "cover" 命中
            contains_word(&lower, keyword)
        } else {
            lower.contains(keyword)
        }
    })
}

/// 文本里是否出现独立成词的 `needle`（两侧不能紧挨字母数字）。
fn contains_word(haystack: &str, needle: &str) -> bool {
    if needle.is_empty() || needle.len() > haystack.len() {
        return false;
    }

    let mut start = 0;
    while start < haystack.len() {
        let Some(found) = haystack[start..].find(needle) else {
            return false;
        };
        let begin = start + found;
        let end = begin + needle.len();

        let left_ok = begin == 0 || !haystack.as_bytes()[begin - 1].is_ascii_alphanumeric();
        let right_ok = end == haystack.len() || !haystack.as_bytes()[end].is_ascii_alphanumeric();
        if left_ok && right_ok {
            return true;
        }

        start = end;
    }

    false
}

/// 歌手串按常见分隔符拆开（`A / B`、`A & B`、`A feat. B` …）。
pub fn split_artists(raw: &str) -> Vec<String> {
    let mut out = Vec::new();
    for part in raw.split([',', '，', '/', '、', '&', ';', '；', '|', '×', '·']) {
        let mut part = part.trim();
        let lower = part.to_lowercase();
        for marker in [" feat. ", " feat ", " ft. ", " ft ", " featuring ", " with "] {
            if let Some(index) = lower.find(marker) {
                part = trim_at_char_boundary(part, index);
                break;
            }
        }
        if !part.is_empty() && !out.iter().any(|item: &String| item == part) {
            out.push(part.to_string());
        }
    }
    out
}

/// 把「歌名 - 歌手」拆成两段；没有分隔符时原样返回。
pub fn split_title_dash(title: &str) -> (String, Option<String>) {
    for separator in [" - ", " – ", " — ", "－"] {
        if let Some(index) = title.find(separator) {
            let head = title[..index].trim();
            let tail = title[index + separator.len()..].trim();
            if !head.is_empty() && !tail.is_empty() {
                return (head.to_string(), Some(tail.to_string()));
            }
        }
    }
    (title.trim().to_string(), None)
}

/// 由原始身份派生出的检索变体（顺序即优先级）。
///
/// 播放器给的标题常带修饰：`(Live)`、`- Remastered 2011`、`feat. xxx`、`【高音质】`，
/// 原样拿去搜几乎必然搜不到 → 先归一，再逐级放宽。
pub fn query_variants(track: &TrackQuery) -> Vec<QueryVariant> {
    let mut out: Vec<QueryVariant> = Vec::new();

    let base = QueryVariant {
        title: track.title.trim().to_string(),
        artist: track.artist.trim().to_string(),
        album: track.album.trim().to_string(),
        duration_ms: track.duration_ms,
    };
    push_variant(&mut out, base);

    // 有些播放器把「歌名 - 歌手」（甚至「歌手 - 歌名」）整串塞进标题
    let (head, tail) = split_title_dash(&track.title);
    let artist_hint = normalize(&track.artist);
    let reversed = !artist_hint.is_empty() && normalize(&head).contains(&artist_hint);
    let (title_main, extra_artist) = if reversed {
        (tail.clone().unwrap_or_else(|| head.clone()), Some(head.clone()))
    } else {
        (head.clone(), tail.clone())
    };

    let mut artists: Vec<String> = Vec::new();
    for raw in [track.artist.as_str(), extra_artist.as_deref().unwrap_or("")] {
        for item in split_artists(raw) {
            let cleaned = collapse_spaces(&item);
            if cleaned.is_empty() {
                continue;
            }
            if artists.iter().any(|existing| existing.eq_ignore_ascii_case(&cleaned)) {
                continue;
            }
            artists.push(cleaned);
        }
    }

    let primary = artists.first().cloned().unwrap_or_default();
    let cleaned = clean_title(&title_main);

    // 1) 净化曲名 + 首位歌手：命中率最高的一组
    push_variant(
        &mut out,
        QueryVariant {
            title: cleaned.clone(),
            artist: primary.clone(),
            album: track.album.trim().to_string(),
            duration_ms: track.duration_ms,
        },
    );

    // 2) 净化曲名 + 第二位歌手（合唱曲常见）
    if let Some(second) = artists.get(1) {
        push_variant(
            &mut out,
            QueryVariant {
                title: cleaned.clone(),
                artist: second.clone(),
                album: track.album.trim().to_string(),
                duration_ms: track.duration_ms,
            },
        );
    }

    // 3) 去掉整段括号：有些曲名的括号是宣传语，不是正式名字
    let relaxed = strip_brackets(&title_main);
    if !relaxed.is_empty() && normalize(&relaxed) != normalize(&cleaned) {
        push_variant(
            &mut out,
            QueryVariant {
                title: relaxed,
                artist: primary.clone(),
                album: track.album.trim().to_string(),
                duration_ms: track.duration_ms,
            },
        );
    }

    // 4) 去掉「 - Live / Remix」尾巴
    let version_relaxed = strip_version_suffix(&title_main);
    if !version_relaxed.is_empty() {
        push_variant(
            &mut out,
            QueryVariant {
                title: version_relaxed,
                artist: primary.clone(),
                album: track.album.trim().to_string(),
                duration_ms: track.duration_ms,
            },
        );
    }

    // 5) 不限歌手：标题对得上就先用，时长负责择优
    push_variant(
        &mut out,
        QueryVariant {
            title: cleaned,
            artist: String::new(),
            album: track.album.trim().to_string(),
            duration_ms: track.duration_ms,
        },
    );

    out
}

fn push_variant(out: &mut Vec<QueryVariant>, variant: QueryVariant) {
    if variant.title.trim().is_empty() {
        return;
    }
    if out.iter().any(|existing| {
        existing.title.eq_ignore_ascii_case(&variant.title)
            && existing.artist.eq_ignore_ascii_case(&variant.artist)
    }) {
        return;
    }
    out.push(variant);
}

/// 候选与查询的匹配得分。
#[derive(Clone, Copy, Debug)]
pub struct MatchScore {
    pub total: f64,
    /// 时长差（毫秒）；未知时为 `f64::MAX`。
    pub duration_diff: f64,
}

/// 给一个候选打分；返回 None 表示明确不认（版本冲突 / 曲名差太远）。
pub fn score_candidate(query: &QueryVariant, candidate: &Candidate) -> Option<MatchScore> {
    let title = title_similarity(&query.title, &candidate.title);
    if title < 45.0 {
        return None;
    }

    if version_conflict(&query.title, &candidate.title) {
        return None;
    }

    // 时长差太多：现场版 / 剪辑版，整首歌的歌词都会偏，直接不认
    if query.duration_ms > 0.0
        && candidate.duration_ms > 0.0
        && (candidate.duration_ms - query.duration_ms).abs() > MAX_DURATION_DIFF_MS
    {
        return None;
    }

    let artist = artist_similarity(&query.artist, &candidate.artist);
    let duration = duration_similarity(query.duration_ms, candidate.duration_ms);

    let both_have_artist = !normalize(&query.artist).is_empty()
        && !normalize(&candidate.artist).is_empty();
    let cross_script = both_have_artist && is_cross_script(&query.artist, &candidate.artist);

    // 同文字系统里歌手完全对不上（甚至毫无相似度）：翻唱 / 同名不同人，不能拿来凑数
    if both_have_artist && !cross_script {
        match artist {
            Some(similarity) if similarity >= ARTIST_REJECT_SCORE => {}
            _ => return None,
        }
    }

    // 跨文字系统的歌手不参与打分（视为「证据缺失」），只把总分封顶
    let artist = if cross_script { None } else { artist };

    let has_artist = artist.is_some();

    let mut total = match (artist, duration) {
        (Some(a), Some(d)) => title * 0.55 + a * 0.30 + d * 0.15,
        (Some(a), None) => title * 0.62 + a * 0.38,
        (None, Some(d)) => title * 0.78 + d * 0.22,
        (None, None) => title,
    };

    if let Some(similarity) = artist {
        if similarity < ARTIST_MISMATCH_SCORE {
            total *= ARTIST_MISMATCH_PENALTY;
        }
    }

    // 专辑做 5% 的微调：同名同歌手的不同专辑，多半是不同录音版本
    let album_query = normalize(&query.album);
    let album_candidate = normalize(&candidate.album);
    if !album_query.is_empty() && !album_candidate.is_empty() {
        let album = string_similarity(&album_query, &album_candidate);
        total = total * 0.95 + album * 0.05;
    }

    // 歌手证据缺失或跨文字系统：总分封顶，宁可低于早退阈值，也不误信翻唱
    if !has_artist || cross_script {
        total = total.min(94.0);
    }

    let duration_diff = match (query.duration_ms > 0.0, candidate.duration_ms > 0.0) {
        (true, true) => (candidate.duration_ms - query.duration_ms).abs(),
        _ => f64::MAX,
    };

    Some(MatchScore {
        total: total.clamp(0.0, 100.0),
        duration_diff,
    })
}

/// 版本标记「有 / 无」不一致 → 明确不是同一版本。
fn version_conflict(query: &str, candidate: &str) -> bool {
    let left = query.to_lowercase();
    let right = candidate.to_lowercase();
    VERSION_MARKERS
        .iter()
        .any(|marker| left.contains(marker) != right.contains(marker))
}

/// 曲名相似度（0~100）：归一后完全一致 100，包含关系 72~99，其余用 Dice / Jaro-Winkler。
pub fn title_similarity(query: &str, candidate: &str) -> f64 {
    let left = normalize(&clean_title(query));
    let right = normalize(&clean_title(candidate));
    string_similarity(&left, &right)
}

fn string_similarity(left: &str, right: &str) -> f64 {
    if left.is_empty() || right.is_empty() {
        return 0.0;
    }
    if left == right {
        return 100.0;
    }
    if left.contains(right) || right.contains(left) {
        let short = left.chars().count().min(right.chars().count()) as f64;
        let long = left.chars().count().max(right.chars().count()) as f64;
        let ratio = if long > 0.0 { short / long } else { 0.0 };
        return 72.0 + 27.0 * ratio;
    }

    let dice = dice_coefficient(left, right);
    let jw = jaro_winkler(left, right);
    (dice.max(jw) * 100.0).clamp(0.0, 100.0)
}

/// 歌手相似度（0~100）；任一侧为空时返回 None（没有可比对的证据）。
pub fn artist_similarity(want: &str, got: &str) -> Option<f64> {
    let want_tokens = split_artists(want);
    let got_tokens = split_artists(got);
    if want_tokens.is_empty() || got_tokens.is_empty() {
        return None;
    }

    let mut best = 0.0f64;
    for left in &want_tokens {
        for right in &got_tokens {
            let a = normalize(left);
            let b = normalize(right);
            if a.is_empty() || b.is_empty() {
                continue;
            }
            best = best.max(string_similarity(&a, &b));
        }
    }

    if best <= 0.0 {
        None
    } else {
        Some(best)
    }
}

/// 时长相似度（0~100）：差 ≤1.5s 满分，≥12s 归零，中间线性。
pub fn duration_similarity(want_ms: f64, got_ms: f64) -> Option<f64> {
    if want_ms <= 0.0 || got_ms <= 0.0 {
        return None;
    }
    let diff = (got_ms - want_ms).abs();
    if diff <= 1_500.0 {
        return Some(100.0);
    }
    if diff >= 12_000.0 {
        return Some(0.0);
    }
    Some(100.0 * (1.0 - (diff - 1_500.0) / 10_500.0))
}

/// 两侧文字系统是否不同（拉丁 vs 中日韩）。
fn is_cross_script(left: &str, right: &str) -> bool {
    let left_latin = has_latin(left);
    let right_latin = has_latin(right);
    let left_cjk = has_cjk(left);
    let right_cjk = has_cjk(right);
    (left_latin && right_cjk) || (left_cjk && right_latin)
}

fn has_latin(text: &str) -> bool {
    text.chars().any(|ch| ch.is_ascii_alphabetic())
}

fn has_cjk(text: &str) -> bool {
    text.chars().any(|ch| {
        matches!(ch as u32,
            0x3040..=0x30ff     // 日文假名
            | 0x3400..=0x4dbf   // 扩展 A
            | 0x4e00..=0x9fff   // 基本汉字
            | 0xac00..=0xd7af   // 韩文
            | 0xf900..=0xfaff)  // 兼容汉字
    })
}

/// 双字组 Dice 系数（0~1）：对中文标题的近似匹配比编辑距离更稳。
fn dice_coefficient(left: &str, right: &str) -> f64 {
    let left_grams = bigrams(left);
    let right_grams = bigrams(right);
    if left_grams.is_empty() || right_grams.is_empty() {
        return 0.0;
    }

    let hits = left_grams.iter().filter(|gram| right_grams.contains(gram)).count();
    (2.0 * hits as f64) / ((left_grams.len() + right_grams.len()) as f64)
}

fn bigrams(text: &str) -> Vec<String> {
    let chars: Vec<char> = text.chars().collect();
    if chars.len() < 2 {
        return chars.iter().map(|ch| ch.to_string()).collect();
    }

    let mut out = Vec::with_capacity(chars.len());
    for index in 0..chars.len() - 1 {
        out.push(format!("{}{}", chars[index], chars[index + 1]));
    }
    out
}

/// Jaro-Winkler 相似度（0~1）。
fn jaro_winkler(left: &str, right: &str) -> f64 {
    let a: Vec<char> = left.chars().collect();
    let b: Vec<char> = right.chars().collect();
    let jaro = jaro(&a, &b);
    if jaro <= 0.7 {
        return jaro;
    }

    let prefix = a
        .iter()
        .zip(b.iter())
        .take(4)
        .take_while(|(left, right)| left == right)
        .count();

    jaro + prefix as f64 * 0.1 * (1.0 - jaro)
}

fn jaro(a: &[char], b: &[char]) -> f64 {
    if a.is_empty() && b.is_empty() {
        return 1.0;
    }
    if a.is_empty() || b.is_empty() {
        return 0.0;
    }

    let window = (a.len().max(b.len()) / 2).saturating_sub(1);
    let mut a_matched = vec![false; a.len()];
    let mut b_matched = vec![false; b.len()];
    let mut matches = 0usize;

    for index in 0..a.len() {
        let start = index.saturating_sub(window);
        let end = (index + window + 1).min(b.len());
        for other in start..end {
            if !b_matched[other] && a[index] == b[other] {
                a_matched[index] = true;
                b_matched[other] = true;
                matches += 1;
                break;
            }
        }
    }

    if matches == 0 {
        return 0.0;
    }

    let mut transpositions = 0usize;
    let mut cursor = 0usize;
    for index in 0..a.len() {
        if !a_matched[index] {
            continue;
        }
        while cursor < b.len() && !b_matched[cursor] {
            cursor += 1;
        }
        if cursor < b.len() && a[index] != b[cursor] {
            transpositions += 1;
        }
        cursor += 1;
    }

    let m = matches as f64;
    (m / a.len() as f64 + m / b.len() as f64 + (m - transpositions as f64 / 2.0) / m) / 3.0
}

/// 单个字符的「视觉宽度权重」：汉字 / 全角 / 假名 / 韩文按 1，其余按 0.55。
///
/// 用来把「时间进度」换算成「文本进度」，也用于合成逐字时间轴。
pub fn char_width(ch: char) -> f64 {
    if ch.is_whitespace() {
        return 0.35;
    }
    let code = ch as u32;
    if matches!(code,
        0x2e80..=0x9fff | 0xac00..=0xd7af | 0xf900..=0xfaff | 0xfe30..=0xfe4f | 0xff00..=0xffef)
    {
        1.0
    } else {
        0.55
    }
}

pub fn text_width(text: &str) -> f64 {
    text.chars().map(char_width).sum()
}

#[cfg(test)]
mod tests {
    use super::*;

    fn track(title: &str, artist: &str) -> TrackQuery {
        TrackQuery {
            title: title.to_string(),
            artist: artist.to_string(),
            album: String::new(),
            duration_ms: 225_000.0,
        }
    }

    fn candidate(title: &str, artist: &str, duration: f64) -> Candidate {
        Candidate {
            identity: "1".into(),
            title: title.into(),
            artist: artist.into(),
            album: String::new(),
            duration_ms: duration,
        }
    }

    #[test]
    fn clean_title_strips_decorations() {
        assert_eq!(clean_title("夜曲"), "夜曲");
        assert_eq!(clean_title("晴天 (Live)"), "晴天");
        assert_eq!(clean_title("Shape of You (feat. XYZ)"), "Shape of You");
        assert_eq!(clean_title("七里香【高音质】"), "七里香");
        assert_eq!(clean_title("稻香 (2011)"), "稻香");
        assert_eq!(clean_title("Discovery (Album)"), "Discovery (Album)");
        assert_eq!(clean_title("夜曲 feat. 杨瑞代"), "夜曲");
    }

    #[test]
    fn variants_handle_dash_forms() {
        let variants = query_variants(&track("周杰伦 - 夜曲", "周杰伦"));
        assert_eq!(variants[0].title, "周杰伦 - 夜曲");
        assert!(variants.iter().any(|v| v.title == "夜曲" && v.artist == "周杰伦"));

        let variants = query_variants(&track("来日方长", "周杰伦 & 杨瑞代"));
        assert!(variants.iter().any(|v| v.artist == "杨瑞代"));
    }

    #[test]
    fn similarity_ranks_versions() {
        assert_eq!(title_similarity("夜曲", "夜曲"), 100.0);
        assert!(title_similarity("夜曲", "夜曲 (Live)") >= 95.0);
        assert!(title_similarity("夜曲", "完全不相干") < 45.0);
    }

    #[test]
    fn score_rejects_conflicts_and_far_durations() {
        let query = query_variants(&track("夜曲", "周杰伦"))[0].clone();

        let good = score_candidate(&query, &candidate("夜曲", "周杰伦", 226_000.0));
        assert!(good.map(|m| m.total >= ADMIT_SCORE).unwrap_or(false));

        // 时长差太大：不是同一个版本
        let far = score_candidate(&query, &candidate("夜曲", "周杰伦", 320_000.0));
        assert!(far.map(|m| m.total < ADMIT_SCORE).unwrap_or(true));

        // 版本标记不一致：直接不认
        assert!(score_candidate(&query, &candidate("夜曲 (Live)", "周杰伦", 226_000.0)).is_none());

        // 翻唱：歌手差太远，分数被压下去
        let cover = score_candidate(&query, &candidate("夜曲", "某翻唱歌手", 226_000.0));
        assert!(cover.map(|m| m.total < 80.0).unwrap_or(true));
    }

    #[test]
    fn cross_script_artist_capped() {
        let query = query_variants(&track("Shape of You", "Ed Sheeran"))[0].clone();
        let match_score = score_candidate(&query, &candidate("Shape of You", "艾德·希兰", 233_000.0))
            .expect("title matches");
        assert!(match_score.total <= 94.0);
    }
}
