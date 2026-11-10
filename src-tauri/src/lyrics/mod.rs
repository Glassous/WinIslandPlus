//! 歌词服务：曲目变化后检索歌词，解析成结构化时间轴并通过 `lyrics://changed` 推送。
//!
//! 与旧实现的区别（这次重写的重点）：
//! - 后端负责**解析**，前端只消费结构化行 / 音节，不再自己啃 LRC 文本；
//! - 多来源并发检索 + 身份评分准入 + 分阶段查询变体（QQ / 网易云 / LRCLIB / 本地）；
//! - 解析结果落盘缓存，逐曲偏移单独持久化，可从设置窗口微调；
//! - 翻译轨、逐字时间轴、间奏、纯音乐都有明确的模型字段。
//!
//! 独占一条线程跑阻塞式 HTTP：切歌很快时旧请求会因曲目键过期而被跳过，
//! 但最新那条一定会在队列里被处理。

mod cache;
mod decode;
mod http;
mod model;
mod offset;
mod parse;
mod sources;
mod text;

use std::sync::mpsc::{channel, Receiver, RecvTimeoutError, Sender};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use tauri::{AppHandle, Emitter};

use crate::log;
use crate::lyrics::cache::LyricsCache;
use crate::lyrics::model::{
    LyricDocument, LyricsProvider, LyricsSnapshot, QueryVariant, ResolvedLyrics, TrackQuery,
};
use crate::lyrics::offset::OffsetStore;
use crate::lyrics::sources::{local as local_source, ONLINE_PROVIDERS};
use crate::lyrics::text::{query_variants, EARLY_ACCEPT_SCORE};

pub use model::LyricOffsetStatus;

pub const EVENT_LYRICS_CHANGED: &str = "lyrics://changed";

/// 未找到时的自动重试间隔（按次数递增）与次数上限。
const RETRY_DELAY_MS: f64 = 12_000.0;
const MAX_RETRIES: u32 = 2;
/// 单个在线来源的时间预算。
const SOURCE_TIMEOUT_MS: f64 = 5_000.0;
/// 一次完整在线检索的时间预算（并发，等于最慢来源的上限再留一点余量）。
const FETCH_BUDGET_MS: f64 = 6_500.0;

/// 一次检索请求（重试时沿用同一份参数，只递增 `attempt`）。
#[derive(Clone)]
struct LyricsRequest {
    key: String,
    track: TrackQuery,
    attempt: u32,
}

enum LyricsCommand {
    Request(LyricsRequest),
}

impl LyricsCommand {
    fn into_request(self) -> LyricsRequest {
        match self {
            Self::Request(request) => request,
        }
    }
}

struct Inner {
    commands: Mutex<Option<Sender<LyricsCommand>>>,
    /// 最新请求的曲目键：网络往返期间用户可能已经切歌，回来时据此丢弃过期结果。
    latest: Mutex<Option<String>>,
    /// 最近一次真正推送出结果的曲目键。
    delivered: Mutex<Option<String>>,
    /// 当前曲目（偏移微调用）。
    current: Mutex<Option<TrackQuery>>,
    /// 最近一次推送的快照（偏移变化时原文重发）。
    last: Mutex<Option<LyricsSnapshot>>,
    app: Mutex<Option<AppHandle>>,
    /// 逐曲偏移记录（设置窗口调整 / 推送时查表）。
    offsets: Mutex<OffsetStore>,
}

/// 歌词服务句柄（clone 廉价）。
#[derive(Clone)]
pub struct LyricsService {
    inner: Arc<Inner>,
}

impl LyricsService {
    pub fn new() -> Self {
        let offsets = OffsetStore::load(offsets_path());
        Self {
            inner: Arc::new(Inner {
                commands: Mutex::new(None),
                latest: Mutex::new(None),
                delivered: Mutex::new(None),
                current: Mutex::new(None),
                last: Mutex::new(None),
                app: Mutex::new(None),
                offsets: Mutex::new(offsets),
            }),
        }
    }

    /// 请求某首歌的歌词：工作线程去重 + 缓存，结果经事件送达。
    pub fn request(&self, title: &str, artist: &str, album: &str, duration_ms: f64) {
        let track = TrackQuery {
            title: title.to_string(),
            artist: artist.to_string(),
            album: album.to_string(),
            duration_ms,
        };
        let key = LyricsCache::key(title, artist, album);

        if let Ok(mut guard) = self.inner.current.lock() {
            *guard = Some(track.clone());
        }
        if let Ok(mut guard) = self.inner.latest.lock() {
            *guard = Some(key.clone());
        }

        let command = LyricsCommand::Request(LyricsRequest {
            key,
            track,
            attempt: 0,
        });

        match self.inner.commands.lock() {
            Ok(guard) => {
                if let Some(tx) = guard.as_ref() {
                    let sent = tx.send(command).is_ok();
                    log::info(&format!(
                        "lyrics: 收到检索请求{}",
                        if sent { "" } else { "（歌词线程已退出）" }
                    ));
                } else {
                    log::warn("lyrics: 歌词线程尚未启动，请求被丢弃");
                }
            }
            Err(_) => log::warn("lyrics: 请求通道不可用"),
        }
    }

    /// 最近一次推送出结果的曲目键（供媒体线程判断请求是否丢失）。
    pub fn delivered_key(&self) -> Option<String> {
        self.inner
            .delivered
            .lock()
            .ok()
            .and_then(|guard| guard.clone())
    }

    /// 启动歌词线程（应用装配时调用一次）。
    pub fn start(&self, app: AppHandle) {
        if let Ok(mut guard) = self.inner.app.lock() {
            *guard = Some(app.clone());
        }

        let (tx, rx) = channel::<LyricsCommand>();
        if let Ok(mut guard) = self.inner.commands.lock() {
            *guard = Some(tx);
        }

        let inner = self.inner.clone();
        std::thread::Builder::new()
            .name("winisland-lyrics".into())
            .spawn(move || run(app, rx, inner))
            .ok();
    }

    /// 当前曲目的偏移状态（设置窗口展示）。
    pub fn offset_status(&self) -> LyricOffsetStatus {
        let track = self.inner.current.lock().ok().and_then(|guard| guard.clone());
        let Some(track) = track else {
            return empty_offset_status();
        };

        let offset_ms = self
            .inner
            .offsets
            .lock()
            .map(|store| store.resolve(&track))
            .unwrap_or(0.0);
        let provider = self
            .inner
            .last
            .lock()
            .ok()
            .and_then(|guard| guard.as_ref().and_then(|snapshot| snapshot.provider));

        LyricOffsetStatus {
            available: true,
            title: track.title,
            artist: track.artist,
            offset_ms,
            provider,
        }
    }

    /// 直接设置当前曲目的偏移（设置窗口的滑块）。
    pub fn set_offset(&self, offset_ms: f64) -> LyricOffsetStatus {
        let track = self.inner.current.lock().ok().and_then(|guard| guard.clone());
        let Some(track) = track else {
            return empty_offset_status();
        };

        let updated = {
            let Ok(mut store) = self.inner.offsets.lock() else {
                return empty_offset_status();
            };
            store.set(&track, offset_ms)
        };

        log::info(&format!("lyrics: 偏移设为 {}", updated as i64));
        self.publish_offset(&track, updated)
    }

    /// 清除当前曲目的偏移。
    pub fn reset_offset(&self) -> LyricOffsetStatus {
        let track = self.inner.current.lock().ok().and_then(|guard| guard.clone());
        let Some(track) = track else {
            return empty_offset_status();
        };

        if let Ok(mut store) = self.inner.offsets.lock() {
            store.set(&track, 0.0);
        }

        log::info("lyrics: 偏移已重置");
        self.publish_offset(&track, 0.0)
    }

    /// 把新偏移写回最近一次快照并重发，岛体立刻按新偏移渲染。
    fn publish_offset(&self, track: &TrackQuery, offset_ms: f64) -> LyricOffsetStatus {
        let app = self.inner.app.lock().ok().and_then(|guard| guard.clone());
        let mut provider = None;

        if let Ok(mut guard) = self.inner.last.lock() {
            if let Some(snapshot) = guard.as_mut() {
                if snapshot.title == track.title && snapshot.artist == track.artist {
                    snapshot.offset_ms = offset_ms;
                    provider = snapshot.provider;
                    if let Some(app) = app {
                        let _ = app.emit(EVENT_LYRICS_CHANGED, snapshot.clone());
                    }
                }
            }
        }

        LyricOffsetStatus {
            available: true,
            title: track.title.clone(),
            artist: track.artist.clone(),
            offset_ms,
            provider,
        }
    }
}

fn empty_offset_status() -> LyricOffsetStatus {
    LyricOffsetStatus {
        available: false,
        title: String::new(),
        artist: String::new(),
        offset_ms: 0.0,
        provider: None,
    }
}

fn run(app: AppHandle, rx: Receiver<LyricsCommand>, inner: Arc<Inner>) {
    let mut cache = LyricsCache::load(cache_path());
    log::info(&format!("lyrics: 本地歌词目录 {}", local_source::dir().display()));

    // 缓存落盘是节流的：一首歌约 50 KB，每切一首就重写整份文件没必要
    let mut last_persist = http::now_ms();

    // 阻塞取请求：任何一条请求都不会被丢掉，最新的那条一定会在队列里等到处理。
    while let Ok(command) = rx.recv() {
        let mut request = command.into_request();

        loop {
            if superseded(&inner, &request.key) {
                break;
            }

            let Some(retry_after) = handle(&app, &mut cache, &inner, &request, &mut last_persist)
            else {
                break;
            };

            // 没找到：等一会儿再试；等待期间来了新请求就优先处理新歌
            match rx.recv_timeout(retry_after) {
                Ok(command) => request = command.into_request(),
                Err(RecvTimeoutError::Timeout) => {
                    if request.attempt >= MAX_RETRIES {
                        break;
                    }
                    request.attempt += 1;
                }
                Err(RecvTimeoutError::Disconnected) => return,
            }
        }
    }

    cache.persist();
    log::info("lyrics: 歌词线程退出");
}

/// 处理一次检索：返回 Some(等待时长) 表示没找到、稍后重试。
fn handle(
    app: &AppHandle,
    cache: &mut LyricsCache,
    inner: &Arc<Inner>,
    request: &LyricsRequest,
    last_persist: &mut f64,
) -> Option<Duration> {
    // 重试时绕过缓存，避免刚失败就又被缓存挡回去
    let cached = if request.attempt == 0 {
        cache.get(&request.key)
    } else {
        None
    };

    if let Some(hit) = cached {
        log::info(&format!("lyrics: 命中解析缓存（{}）", hit.provider.label()));
        if superseded(inner, &request.key) {
            return None;
        }
        let snapshot = build_snapshot(
            inner,
            &request.track,
            Some(hit.provider),
            &hit.doc,
            &hit.matched_title,
            &hit.matched_artist,
            true,
        );
        emit(app, inner, &request.key, snapshot);
        return None;
    }

    log::info(&format!("lyrics: 开始检索（第 {} 次）", request.attempt + 1));
    let resolved = resolve(&request.track);

    match &resolved {
        Some(hit) => log::info(&format!(
            "lyrics: 命中 {} 歌词（评分 {}）",
            hit.provider.label(),
            hit.score.round() as i64
        )),
        None => log::info("lyrics: 未找到可用歌词"),
    }

    if superseded(inner, &request.key) {
        return None;
    }

    if let Some(hit) = resolved.as_ref() {
        cache.put(
            request.key.clone(),
            hit.provider,
            &hit.doc,
            &hit.matched_title,
            &hit.matched_artist,
        );

        // 首条与之后每 20 秒落一次盘：既能尽快把结果留在磁盘上，又不会每切一首就重写整份
        let now = http::now_ms();
        if cache.len() <= 1 || now - *last_persist > 20_000.0 {
            cache.persist();
            *last_persist = now;
        }

        let snapshot = build_snapshot(
            inner,
            &request.track,
            Some(hit.provider),
            &hit.doc,
            &hit.matched_title,
            &hit.matched_artist,
            false,
        );
        emit(app, inner, &request.key, snapshot);
        return None;
    }

    let empty = LyricDocument::default();
    let snapshot = build_snapshot(inner, &request.track, None, &empty, "", "", false);
    emit(app, inner, &request.key, snapshot);

    if request.attempt < MAX_RETRIES {
        let delay = RETRY_DELAY_MS * (request.attempt as f64 + 1.0);
        log::info(&format!("lyrics: {} 秒后重试检索", (delay / 1_000.0) as i64));
        return Some(Duration::from_millis(delay as u64));
    }

    None
}

fn build_snapshot(
    inner: &Arc<Inner>,
    track: &TrackQuery,
    provider: Option<LyricsProvider>,
    doc: &LyricDocument,
    matched_title: &str,
    matched_artist: &str,
    cached: bool,
) -> LyricsSnapshot {
    let offset_ms = inner
        .offsets
        .lock()
        .map(|store| store.resolve(track))
        .unwrap_or(0.0);

    LyricsSnapshot {
        title: track.title.clone(),
        artist: track.artist.clone(),
        album_title: track.album.clone(),
        provider,
        lines: doc.lines.clone(),
        timing: doc.timing,
        pure_music: doc.pure_music,
        offset_ms,
        duration_ms: track.duration_ms,
        matched_title: matched_title.to_string(),
        matched_artist: matched_artist.to_string(),
        cached,
    }
}

fn emit(app: &AppHandle, inner: &Arc<Inner>, key: &str, snapshot: LyricsSnapshot) {
    if let Ok(mut guard) = inner.delivered.lock() {
        *guard = Some(key.to_string());
    }
    if let Ok(mut guard) = inner.last.lock() {
        *guard = Some(snapshot.clone());
    }
    let _ = app.emit(EVENT_LYRICS_CHANGED, snapshot);
}

/// 该曲目键是否已经被更新的请求取代（结果没人要了）。
fn superseded(inner: &Arc<Inner>, key: &str) -> bool {
    inner
        .latest
        .lock()
        .map(|latest| latest.as_deref() != Some(key))
        .unwrap_or(false)
}

// ---------------- 检索编排 ----------------

fn resolve(track: &TrackQuery) -> Option<ResolvedLyrics> {
    let variants: Vec<QueryVariant> = query_variants(track);

    // 本地文件优先：不需要联网，用户自己放的歌词可信度最高
    if let Some(hit) = local_source::resolve(track) {
        log::info("lyrics: local 命中");
        return Some(hit);
    }

    resolve_online(track, &variants)
}

/// 在线来源并发检索：谁先给出高置信结果就先返回，否则等齐后按分数 + 来源可信度择优。
fn resolve_online(track: &TrackQuery, variants: &[QueryVariant]) -> Option<ResolvedLyrics> {
    let deadline = http::now_ms() + FETCH_BUDGET_MS;
    let (tx, rx) = channel::<(LyricsProvider, Option<ResolvedLyrics>)>();

    let mut spawned = 0usize;
    for provider in ONLINE_PROVIDERS {
        let sender = tx.clone();
        let track = track.clone();
        let variants = variants.to_vec();
        let source_deadline = (http::now_ms() + SOURCE_TIMEOUT_MS).min(deadline);

        let spawned_ok = std::thread::Builder::new()
            .name(format!("lyrics-{}", provider.label()))
            .spawn(move || {
                let result = sources::resolve(provider, &track, &variants, source_deadline);
                let _ = sender.send((provider, result));
            });
        if spawned_ok.is_ok() {
            spawned += 1;
        }
    }
    drop(tx);

    let mut outcomes: Vec<(LyricsProvider, ResolvedLyrics)> = Vec::new();
    let mut remaining = spawned;

    while remaining > 0 {
        let wait_ms = (deadline - http::now_ms()).max(1.0);
        match rx.recv_timeout(Duration::from_millis(wait_ms as u64)) {
            Ok((provider, Some(resolved))) => {
                remaining -= 1;
                let high_confidence = resolved.score >= EARLY_ACCEPT_SCORE;
                let best_trust = provider == LyricsProvider::Qq;
                outcomes.push((provider, resolved));

                // QQ 是可信度最高的在线源：它给出高置信结果就不必再等别家
                if high_confidence && best_trust {
                    log::info("lyrics: qq 高置信命中，提前结束检索");
                    break;
                }
            }
            Ok((_, None)) => remaining -= 1,
            Err(RecvTimeoutError::Timeout) | Err(RecvTimeoutError::Disconnected) => break,
        }
    }

    outcomes.sort_by(|left, right| {
        right
            .1
            .score
            .partial_cmp(&left.1.score)
            .unwrap_or(std::cmp::Ordering::Equal)
            .then(left.0.trust_rank().cmp(&right.0.trust_rank()))
    });

    outcomes.into_iter().next().map(|(_, resolved)| resolved)
}

fn cache_path() -> std::path::PathBuf {
    log::root_dir().join("lyrics-cache.json")
}

fn offsets_path() -> std::path::PathBuf {
    log::root_dir().join("lyrics-offsets.json")
}

#[cfg(test)]
mod tests {
    use crate::lyrics::cache::LyricsCache;
    use crate::lyrics::model::TrackQuery;
    use crate::lyrics::text::query_variants;

    #[test]
    fn track_key_matches_frontend() {
        let key = LyricsCache::key("夜曲", "周杰伦", "十一月的萧邦");
        assert_eq!(key, "夜曲\u{1f}周杰伦\u{1f}十一月的萧邦");
    }

    /// 联网冒烟：`cargo test --lib lyrics::tests::live_pipeline_smoke -- --ignored --nocapture`
    ///
    /// 只打印来源、评分与句数，不写任何曲目信息到日志。
    #[test]
    #[ignore = "需要联网"]
    fn live_pipeline_smoke() {
        let track = TrackQuery {
            title: "夜曲".to_string(),
            artist: "周杰伦".to_string(),
            album: "十一月的萧邦".to_string(),
            duration_ms: 226_000.0,
        };
        let variants = query_variants(&track);
        let deadline = crate::lyrics::http::now_ms() + 20_000.0;

        for provider in super::ONLINE_PROVIDERS {
            match super::sources::resolve(provider, &track, &variants, deadline) {
                Some(hit) => {
                    let first = hit.doc.lines.iter().find(|line| !line.text.is_empty());
                    let syllables = hit.doc.lines.iter().map(|line| line.syllables.len()).sum::<usize>();
                    let bytes = serde_json::to_string(&hit.doc).map(|text| text.len()).unwrap_or(0);
                    println!(
                        "{} -> 评分 {:.0}，{} 句，{:?}，{} 个音节，约 {} KB，首句 {}",
                        provider.label(),
                        hit.score,
                        hit.doc.lines.len(),
                        hit.doc.timing,
                        syllables,
                        bytes / 1024,
                        first.map(|line| line.text.chars().take(16).collect::<String>()).unwrap_or_default()
                    );
                }
                None => println!("{} -> 未命中", provider.label()),
            }
        }
    }
}
