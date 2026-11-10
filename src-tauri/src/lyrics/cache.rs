//! 解析结果缓存（内存 + 磁盘）。
//!
//! 参考 TaskbarLyrics 的 `LyricPipelineCache`：缓存的不是原始 LRC，而是**解析后的文档**，
//! 因此再次播放同一首歌时连解析都省了；带解析器版本号，算法一改就整体失效。
//! 与它不同的是这里额外做了 TTL 和容量上限（它只按 key 失效），避免文件无限膨胀。

use std::collections::HashMap;
use std::fs;
use std::path::PathBuf;
use std::time::{SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};

use crate::log;
use crate::lyrics::model::{LyricDocument, LyricsProvider, PARSER_VERSION};

const CACHE_VERSION: u32 = 1;
/// 缓存条目上限。单曲解析结果约 40~50 KB（音节占大头），150 首约 6 MB。
const CACHE_LIMIT: usize = 150;
/// 条目时效：一个月没再听就丢掉。
const CACHE_TTL_MS: f64 = 30.0 * 24.0 * 60.0 * 60_000.0;

#[derive(Serialize, Deserialize, Clone)]
#[serde(rename_all = "PascalCase")]
struct CacheEntry {
    provider: LyricsProvider,
    doc: LyricDocument,
    matched_title: String,
    matched_artist: String,
    used_ms: f64,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct CacheFile {
    version: u32,
    parser_version: u32,
    entries: HashMap<String, CacheEntry>,
}

/// 缓存命中结果。
pub struct CacheHit {
    pub provider: LyricsProvider,
    pub doc: LyricDocument,
    pub matched_title: String,
    pub matched_artist: String,
}

pub struct LyricsCache {
    path: PathBuf,
    entries: HashMap<String, CacheEntry>,
}

impl LyricsCache {
    /// 曲目键：标题 + 歌手 + 专辑（与 `trackKeyOf` 同构）。
    pub fn key(title: &str, artist: &str, album: &str) -> String {
        format!("{title}\u{1f}{artist}\u{1f}{album}")
    }

    pub fn load(path: PathBuf) -> Self {
        let mut entries = HashMap::new();

        if let Ok(text) = fs::read_to_string(&path) {
            match serde_json::from_str::<CacheFile>(&text) {
                Ok(file) if file.version == CACHE_VERSION && file.parser_version == PARSER_VERSION => {
                    entries = file.entries;
                    log::info(&format!("lyrics: 已加载解析缓存 {} 条", entries.len()));
                }
                Ok(_) => log::info("lyrics: 解析缓存版本不匹配，已丢弃"),
                Err(_) => {
                    log::warn("lyrics: 解析缓存损坏，已丢弃");
                    let _ = fs::remove_file(&path);
                }
            }
        }

        Self { path, entries }
    }

    pub fn get(&mut self, key: &str) -> Option<CacheHit> {
        let now = now_ms();
        let expired = {
            let entry = self.entries.get(key)?;
            now - entry.used_ms > CACHE_TTL_MS || entry.doc.is_empty()
        };

        if expired {
            self.entries.remove(key);
            return None;
        }

        let entry = self.entries.get_mut(key)?;
        entry.used_ms = now;
        Some(CacheHit {
            provider: entry.provider,
            doc: entry.doc.clone(),
            matched_title: entry.matched_title.clone(),
            matched_artist: entry.matched_artist.clone(),
        })
    }

    pub fn put(
        &mut self,
        key: String,
        provider: LyricsProvider,
        doc: &LyricDocument,
        matched_title: &str,
        matched_artist: &str,
    ) {
        if doc.is_empty() {
            return;
        }

        let now = now_ms();
        self.entries.insert(
            key,
            CacheEntry {
                provider,
                doc: doc.clone(),
                matched_title: matched_title.to_string(),
                matched_artist: matched_artist.to_string(),
                used_ms: now,
            },
        );

        self.evict(now);
    }

    pub fn len(&self) -> usize {
        self.entries.len()
    }

    fn evict(&mut self, now: f64) {
        self.entries
            .retain(|_, entry| now - entry.used_ms <= CACHE_TTL_MS);

        if self.entries.len() <= CACHE_LIMIT {
            return;
        }

        let mut keys: Vec<(String, f64)> = self
            .entries
            .iter()
            .map(|(key, entry)| (key.clone(), entry.used_ms))
            .collect();
        keys.sort_by(|left, right| left.1.partial_cmp(&right.1).unwrap_or(std::cmp::Ordering::Equal));

        let remove = self.entries.len().saturating_sub(CACHE_LIMIT);
        for (key, _) in keys.into_iter().take(remove) {
            self.entries.remove(&key);
        }
    }

    /// 原子落盘（临时文件 + 替换）。
    pub fn persist(&self) {
        if let Some(parent) = self.path.parent() {
            let _ = fs::create_dir_all(parent);
        }

        let file = CacheFile {
            version: CACHE_VERSION,
            parser_version: PARSER_VERSION,
            entries: self.entries.clone(),
        };

        let json = match serde_json::to_string(&file) {
            Ok(text) => text,
            Err(err) => {
                log::warn(&format!("lyrics: 解析缓存序列化失败（{err}）"));
                return;
            }
        };

        let temp = self.path.with_extension("json.tmp");
        if fs::write(&temp, json.as_bytes()).is_err() {
            log::warn("lyrics: 解析缓存写入失败");
            return;
        }
        if fs::rename(&temp, &self.path).is_err() {
            let _ = fs::remove_file(&temp);
        }
    }
}

fn now_ms() -> f64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|duration| duration.as_millis() as f64)
        .unwrap_or(0.0)
}
