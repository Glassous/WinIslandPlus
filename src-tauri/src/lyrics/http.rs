//! 歌词来源通用的 HTTP 小工具与检索编排。
//!
//! 每个来源只需提供两个闭包：`search(变体) -> 候选列表`、`fetch(候选) -> 原始载荷`，
//! 分阶段检索、评分排序、逐个尝试取词都由 [`resolve`] 统一完成 —— 与 TaskbarLyrics 的
//! `LyricSearchStageExecutor` 一致：一旦某个阶段出现高置信候选就提前收工。

use std::time::{Duration, SystemTime, UNIX_EPOCH};

use crate::log;
use crate::lyrics::model::{
    Candidate, LyricsProvider, QueryVariant, RawLyrics, ResolvedLyrics, TrackQuery,
};
use crate::lyrics::parse::parse_raw;
use crate::lyrics::text::{score_candidate, ADMIT_SCORE, EARLY_ACCEPT_SCORE};

pub const USER_AGENT: &str =
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) \
     Chrome/120.0.0.0 Safari/537.36 WinIslandPlus/1.2";

/// 单个 HTTP 请求的超时。
pub const REQUEST_TIMEOUT: Duration = Duration::from_secs(4);
/// 一轮检索最多尝试几个查询变体。
const MAX_VARIANTS: usize = 4;
/// 每个来源最多尝试几个候选取词。
const MAX_CANDIDATES: usize = 3;

#[derive(Debug, Clone, Copy)]
pub enum HttpError {
    /// 连接失败 / 超时：等价于「此刻没有网络」。
    Offline,
    /// 接口返回了错误状态码。
    Status(u16),
    /// 返回了内容但不是预期的 JSON。
    Parse,
}

impl HttpError {
    pub fn label(self) -> &'static str {
        match self {
            Self::Offline => "网络不可用",
            Self::Status(401 | 403) => "接口拒绝访问",
            Self::Status(404) => "接口不存在",
            Self::Status(429) => "接口限流",
            Self::Status(_) => "接口返回错误",
            Self::Parse => "返回内容无法解析",
        }
    }
}

pub fn read_json(result: Result<ureq::Response, ureq::Error>) -> Result<serde_json::Value, HttpError> {
    match result {
        Ok(response) => response.into_json().map_err(|_| HttpError::Parse),
        Err(ureq::Error::Status(code, _)) => Err(HttpError::Status(code)),
        Err(_) => Err(HttpError::Offline),
    }
}

/// 某个来源的一次完整检索。
pub fn resolve<F, G>(
    provider: LyricsProvider,
    track: &TrackQuery,
    variants: &[QueryVariant],
    deadline_ms: f64,
    search: F,
    fetch: G,
) -> Option<ResolvedLyrics>
where
    F: Fn(&QueryVariant) -> Result<Vec<Candidate>, HttpError>,
    G: Fn(&Candidate) -> Result<Option<RawLyrics>, HttpError>,
{
    let mut scored: Vec<(f64, f64, Candidate)> = Vec::new();

    for variant in variants.iter().take(MAX_VARIANTS) {
        if now_ms() > deadline_ms {
            break;
        }

        match search(variant) {
            Ok(candidates) => {
                for candidate in candidates {
                    let Some(matched) = score_candidate(variant, &candidate) else {
                        continue;
                    };
                    if matched.total < ADMIT_SCORE {
                        continue;
                    }
                    scored.push((matched.total, matched.duration_diff, candidate));
                }
            }
            Err(error) => {
                log::warn(&format!(
                    "lyrics: {} 检索失败（{}）",
                    provider.label(),
                    error.label()
                ));
            }
        }

        if scored.iter().map(|item| item.0).fold(0.0, f64::max) >= EARLY_ACCEPT_SCORE {
            break;
        }
    }

    if scored.is_empty() {
        return None;
    }

    // 同一个条目可能被多个变体命中：按 identity 去重，保留最高分
    scored.sort_by(|left, right| {
        right
            .0
            .partial_cmp(&left.0)
            .unwrap_or(std::cmp::Ordering::Equal)
            .then(left.1.partial_cmp(&right.1).unwrap_or(std::cmp::Ordering::Equal))
    });
    let mut unique: Vec<(f64, f64, Candidate)> = Vec::with_capacity(scored.len());
    for item in scored {
        if unique.iter().any(|existing| existing.2.identity == item.2.identity) {
            continue;
        }
        unique.push(item);
    }

    for (score, _, candidate) in unique.into_iter().take(MAX_CANDIDATES) {
        if now_ms() > deadline_ms {
            break;
        }

        match fetch(&candidate) {
            Ok(Some(raw)) => {
                let doc = parse_raw(&raw, &track.title, track.duration_ms);
                if doc.is_empty() {
                    log::info(&format!("lyrics: {} 返回的内容没有可用时间轴", provider.label()));
                    continue;
                }
                return Some(ResolvedLyrics {
                    provider,
                    doc,
                    score,
                    matched_title: candidate.title,
                    matched_artist: candidate.artist,
                });
            }
            Ok(None) => continue,
            Err(error) => {
                log::warn(&format!(
                    "lyrics: {} 取词失败（{}）",
                    provider.label(),
                    error.label()
                ));
                // 网络不通时再试其它候选也是白等
                if matches!(error, HttpError::Offline) {
                    break;
                }
            }
        }
    }

    None
}

/// 文本里是否至少有一个时间标签（`[分:秒]` 或 `[开始,时长]`）。
pub fn has_time_tags(text: &str) -> bool {
    let bytes = text.as_bytes();
    let mut index = 0;

    while index + 3 < bytes.len() {
        if bytes[index] == b'[' {
            let mut cursor = index + 1;
            let digits_start = cursor;
            while cursor < bytes.len() && bytes[cursor].is_ascii_digit() {
                cursor += 1;
            }
            if cursor > digits_start && cursor < bytes.len() {
                if bytes[cursor] == b':' || bytes[cursor] == b',' {
                    return true;
                }
            }
        }
        index += 1;
    }

    false
}

pub fn now_ms() -> f64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|duration| duration.as_millis() as f64)
        .unwrap_or(0.0)
}
