//! 逐曲歌词偏移存储。
//!
//! 时间对不上时不改歌词本身，而是给这首歌记一个偏移量（像 TaskbarLyrics 的
//! `TrackLyricOffsetStore`）：
//! - 键 = 归一化曲名 + 归一化歌手 + 时长桶（2 秒一桶），同一首歌的不同码率 / 剪辑版
//!   落在邻近桶里，靠 ±4 秒容差命中；
//! - 时长未知（直播 / 部分播放器）落到 0 号桶兜底；
//! - 偏移 0 等价于删除记录，范围 ±5 秒。

use std::collections::HashMap;
use std::fs;
use std::path::PathBuf;
use std::time::{SystemTime, UNIX_EPOCH};

use serde::{Deserialize, Serialize};

use crate::log;
use crate::lyrics::model::TrackQuery;
use crate::lyrics::text::normalize;

const FILE_VERSION: u32 = 1;
/// 偏移范围（毫秒）。
pub const OFFSET_LIMIT_MS: f64 = 5_000.0;
/// 时长分桶宽度（毫秒）。
const BUCKET_MS: f64 = 2_000.0;
/// 邻近桶容差（毫秒）。
const NEAR_MS: f64 = 4_000.0;
/// 记录条数上限。
const ENTRY_LIMIT: usize = 2_000;

#[derive(Serialize, Deserialize, Clone)]
#[serde(rename_all = "PascalCase")]
struct OffsetEntry {
    offset_ms: f64,
    duration_ms: f64,
    title: String,
    artist: String,
    updated_ms: f64,
}

#[derive(Serialize, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct OffsetFile {
    version: u32,
    entries: HashMap<String, OffsetEntry>,
}

pub struct OffsetStore {
    path: PathBuf,
    entries: HashMap<String, OffsetEntry>,
}

impl OffsetStore {
    pub fn load(path: PathBuf) -> Self {
        let mut entries = HashMap::new();

        if let Ok(text) = fs::read_to_string(&path) {
            match serde_json::from_str::<OffsetFile>(&text) {
                Ok(file) if file.version == FILE_VERSION => entries = file.entries,
                Ok(_) => log::info("lyrics: 偏移记录版本不匹配，已丢弃"),
                Err(_) => {
                    log::warn("lyrics: 偏移记录损坏，已丢弃");
                    let _ = fs::remove_file(&path);
                }
            }
        }

        Self { path, entries }
    }

    /// 查这首歌的偏移；没记录时为 0。
    pub fn resolve(&self, track: &TrackQuery) -> f64 {
        let title = normalize(&track.title);
        let artist = normalize(&track.artist);
        if title.is_empty() {
            return 0.0;
        }

        let bucket = bucket_of(track.duration_ms);
        let exact = entry_key(&title, &artist, bucket);
        if let Some(entry) = self.entries.get(&exact) {
            return entry.offset_ms;
        }

        if track.duration_ms > 0.0 {
            let target = track.duration_ms;
            let mut best: Option<(f64, f64, f64)> = None; // (距离, 更新时间, 偏移)
            for entry in self.entries.values() {
                if normalize(&entry.title) != title || normalize(&entry.artist) != artist {
                    continue;
                }
                if entry.duration_ms <= 0.0 {
                    continue;
                }
                let distance = (entry.duration_ms - target).abs();
                if distance > NEAR_MS {
                    continue;
                }
                let better = match best {
                    None => true,
                    Some((best_distance, best_updated, _)) => {
                        distance < best_distance
                            || (distance == best_distance && entry.updated_ms > best_updated)
                    }
                };
                if better {
                    best = Some((distance, entry.updated_ms, entry.offset_ms));
                }
            }
            if let Some((_, _, offset)) = best {
                return offset;
            }
        }

        // 时长未知时的兜底记录
        self.entries
            .get(&entry_key(&title, &artist, 0))
            .map(|entry| entry.offset_ms)
            .unwrap_or(0.0)
    }

    /// 设置偏移并返回最终生效值（offset 为 0 时删除记录）。
    pub fn set(&mut self, track: &TrackQuery, offset_ms: f64) -> f64 {
        let title = normalize(&track.title);
        let artist = normalize(&track.artist);
        if title.is_empty() {
            return 0.0;
        }

        let offset = if offset_ms.is_finite() {
            offset_ms.clamp(-OFFSET_LIMIT_MS, OFFSET_LIMIT_MS)
        } else {
            0.0
        };

        // 同一个「曲名 + 歌手」的邻近桶只保留一条，避免越调越多
        let near: Vec<String> = self
            .entries
            .iter()
            .filter(|(_, entry)| {
                let same_track =
                    normalize(&entry.title) == title && normalize(&entry.artist) == artist;
                if !same_track {
                    return false;
                }
                entry.duration_ms <= 0.0
                    || (entry.duration_ms - track.duration_ms).abs() <= NEAR_MS
            })
            .map(|(key, _)| key.clone())
            .collect();
        for key in near {
            self.entries.remove(&key);
        }

        if offset != 0.0 {
            let key = entry_key(&title, &artist, bucket_of(track.duration_ms));
            self.entries.insert(
                key,
                OffsetEntry {
                    offset_ms: offset,
                    duration_ms: track.duration_ms,
                    title: track.title.trim().to_string(),
                    artist: track.artist.trim().to_string(),
                    updated_ms: now_ms(),
                },
            );
        }

        self.trim();
        self.persist();
        offset
    }

    fn trim(&mut self) {
        if self.entries.len() <= ENTRY_LIMIT {
            return;
        }

        let mut keys: Vec<(String, f64)> = self
            .entries
            .iter()
            .map(|(key, entry)| (key.clone(), entry.updated_ms))
            .collect();
        keys.sort_by(|left, right| left.1.partial_cmp(&right.1).unwrap_or(std::cmp::Ordering::Equal));

        let extra = self.entries.len().saturating_sub(ENTRY_LIMIT);
        for (key, _) in keys.into_iter().take(extra) {
            self.entries.remove(&key);
        }
    }

    fn persist(&self) {
        if let Some(parent) = self.path.parent() {
            let _ = fs::create_dir_all(parent);
        }

        let file = OffsetFile {
            version: FILE_VERSION,
            entries: self.entries.clone(),
        };
        let Ok(json) = serde_json::to_string(&file) else {
            log::warn("lyrics: 偏移记录序列化失败");
            return;
        };

        let temp = self.path.with_extension("json.tmp");
        if fs::write(&temp, json.as_bytes()).is_err() {
            log::warn("lyrics: 偏移记录写入失败");
            return;
        }
        if fs::rename(&temp, &self.path).is_err() {
            let _ = fs::remove_file(&temp);
        }
    }
}

fn bucket_of(duration_ms: f64) -> i64 {
    if !duration_ms.is_finite() || duration_ms <= 0.0 {
        return 0;
    }
    (duration_ms / BUCKET_MS).round() as i64
}

fn entry_key(title: &str, artist: &str, bucket: i64) -> String {
    format!("{title}\u{1f}{artist}\u{1f}{bucket}")
}

fn now_ms() -> f64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|duration| duration.as_millis() as f64)
        .unwrap_or(0.0)
}
