//! LRCLIB：英文 / 国际曲目的兜底来源。
//!
//! 只认带时间轴的 `syncedLyrics`；`plainLyrics` 在岛上没有意义（无法对位），直接跳过。

use crate::lyrics::http::{has_time_tags, read_json, HttpError, REQUEST_TIMEOUT, USER_AGENT};
use crate::lyrics::model::{Candidate, LyricFormat, QueryVariant, RawLyrics};

pub fn search(variant: &QueryVariant) -> Result<Vec<Candidate>, HttpError> {
    let mut request = ureq::get("https://lrclib.net/api/search")
        .timeout(REQUEST_TIMEOUT)
        .set("User-Agent", USER_AGENT);
    request = request.query("track_name", &variant.title);
    if !variant.artist.trim().is_empty() {
        request = request.query("artist_name", &variant.artist);
    }

    let value = read_json(request.call())?;
    let Some(records) = value.as_array() else {
        return Ok(Vec::new());
    };

    let mut out = Vec::with_capacity(records.len());
    for record in records {
        let Some(id) = record.get("id").and_then(|node| node.as_i64()) else {
            continue;
        };
        let title = record
            .get("trackName")
            .and_then(|node| node.as_str())
            .unwrap_or("");
        if title.trim().is_empty() {
            continue;
        }

        out.push(Candidate {
            identity: id.to_string(),
            title: title.to_string(),
            artist: record
                .get("artistName")
                .and_then(|node| node.as_str())
                .unwrap_or("")
                .to_string(),
            album: record
                .get("albumName")
                .and_then(|node| node.as_str())
                .unwrap_or("")
                .to_string(),
            duration_ms: record
                .get("duration")
                .and_then(|node| node.as_f64())
                .map(|seconds| seconds * 1000.0)
                .unwrap_or(0.0),
        });
    }

    Ok(out)
}

pub fn fetch(candidate: &Candidate) -> Result<Option<RawLyrics>, HttpError> {
    let value = read_json(
        ureq::get(&format!("https://lrclib.net/api/get/{}", candidate.identity))
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .call(),
    )?;

    let instrumental = value
        .get("instrumental")
        .and_then(|node| node.as_bool())
        .unwrap_or(false);

    let synced = value
        .get("syncedLyrics")
        .and_then(|node| node.as_str())
        .unwrap_or("");

    if synced.trim().is_empty() || !has_time_tags(synced) {
        // 纯音乐条目：让上层知道「确实没有歌词」，而不是继续当作失败重试
        if instrumental {
            return Ok(Some(RawLyrics {
                format: LyricFormat::Lrc,
                text: "[00:00.00]纯音乐，请欣赏".to_string(),
                pure_music: true,
            }));
        }
        return Ok(None);
    }

    Ok(Some(RawLyrics {
        format: LyricFormat::Lrc,
        text: synced.to_string(),
        pure_music: false,
    }))
}
