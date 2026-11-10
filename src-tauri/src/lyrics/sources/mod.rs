//! 歌词来源：QQ 音乐 / 网易云音乐 / LRCLIB / 本地文件。
//!
//! 优先级与 TaskbarLyrics 的 `OnlineTrustOrder` 一致（QQ → 网易云 → LRCLIB），
//! 本地文件排在在线源之前判断：用户自己放的歌词可信度最高，也最省时间。

pub mod local;
pub mod lrclib;
pub mod netease;
pub mod qq;

use crate::lyrics::http;
use crate::lyrics::model::{LyricsProvider, QueryVariant, ResolvedLyrics, TrackQuery};

/// 需要联网的来源（本地文件不走 HTTP，单独判定）。
pub const ONLINE_PROVIDERS: [LyricsProvider; 3] = [
    LyricsProvider::Qq,
    LyricsProvider::Netease,
    LyricsProvider::Lrclib,
];

pub fn resolve(
    provider: LyricsProvider,
    track: &TrackQuery,
    variants: &[QueryVariant],
    deadline_ms: f64,
) -> Option<ResolvedLyrics> {
    match provider {
        LyricsProvider::Qq => http::resolve(
            LyricsProvider::Qq,
            track,
            variants,
            deadline_ms,
            qq::search,
            qq::fetch,
        ),
        LyricsProvider::Netease => http::resolve(
            LyricsProvider::Netease,
            track,
            variants,
            deadline_ms,
            netease::search,
            netease::fetch,
        ),
        LyricsProvider::Lrclib => http::resolve(
            LyricsProvider::Lrclib,
            track,
            variants,
            deadline_ms,
            lrclib::search,
            lrclib::fetch,
        ),
        LyricsProvider::Local => local::resolve(track),
    }
}
