//! QQ 音乐：搜索拿 songmid，再取歌词。
//!
//! `fcg_query_lyric_new.fcg` 默认返回 base64 的歌词，有些曲目只给明文 LRC，两种都认。
//! QRC（加密逐字）不在本项目内解密，逐字能力由网易云 YRC / 增强型 LRC / 合成音节兜底。

use serde_json::json;

use crate::lyrics::decode::{decode_base64, looks_hex};
use crate::lyrics::http::{has_time_tags, read_json, HttpError, REQUEST_TIMEOUT, USER_AGENT};
use crate::lyrics::model::{Candidate, LyricFormat, QueryVariant, RawLyrics};

pub fn search(variant: &QueryVariant) -> Result<Vec<Candidate>, HttpError> {
    let keyword = if variant.artist.trim().is_empty() {
        variant.title.clone()
    } else {
        format!("{} {}", variant.title, variant.artist)
    };

    // 经典搜索接口返回结构最稳（songmid / 曲名 / 歌手 / 时长都不缺），
    // 新接口（musicu.fcg）作为兜底：它对部分网络会直接回 500001。
    match search_classic(&keyword) {
        Ok(list) if !list.is_empty() => Ok(list),
        Ok(_) => search_musicu(&keyword),
        Err(error) => match search_musicu(&keyword) {
            Ok(list) if !list.is_empty() => Ok(list),
            _ => Err(error),
        },
    }
}

fn search_classic(keyword: &str) -> Result<Vec<Candidate>, HttpError> {
    let value = read_json(
        ureq::get("https://c.y.qq.com/soso/fcgi-bin/client_search_cp")
            .query("format", "json")
            .query("n", "10")
            .query("p", "1")
            .query("w", keyword)
            .query("cr", "1")
            .query("g_tk", "5381")
            .query("t", "0")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", "https://y.qq.com/")
            .call(),
    )?;

    let Some(songs) = value
        .pointer("/data/song/list")
        .and_then(|node| node.as_array())
    else {
        return Ok(Vec::new());
    };

    let mut out = Vec::with_capacity(songs.len());
    for song in songs {
        let mid = song.get("songmid").and_then(|node| node.as_str()).unwrap_or("");
        let name = song.get("songname").and_then(|node| node.as_str()).unwrap_or("");
        if mid.is_empty() || name.trim().is_empty() {
            continue;
        }

        out.push(Candidate {
            identity: mid.to_string(),
            title: name.to_string(),
            artist: join_singers(song.get("singer")),
            album: song
                .get("albumname")
                .and_then(|node| node.as_str())
                .unwrap_or("")
                .to_string(),
            duration_ms: seconds_to_ms(song.get("interval")),
        });
    }

    Ok(out)
}

fn search_musicu(keyword: &str) -> Result<Vec<Candidate>, HttpError> {
    let body = json!({
        "comm": { "ct": 19, "cv": 1859, "uin": "0" },
        "req": {
            "method": "DoSearchForQQMusicDesktop",
            "module": "music.search.SearchCgiService",
            "param": { "num_per_page": 10, "page_num": 1, "query": keyword, "search_type": 0 }
        }
    });

    let value = read_json(
        ureq::post("https://u.y.qq.com/cgi-bin/musicu.fcg")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", "https://y.qq.com/")
            .set("Content-Type", "application/json")
            .send_string(&body.to_string()),
    )?;

    let Some(songs) = value
        .pointer("/req/data/body/song/list")
        .and_then(|node| node.as_array())
    else {
        return Ok(Vec::new());
    };

    let mut out = Vec::with_capacity(songs.len());
    for song in songs {
        let mid = song.get("mid").and_then(|node| node.as_str()).unwrap_or("");
        if mid.is_empty() {
            continue;
        }

        // `name` 通常是正式曲名，`title` 有时带 (Live) 之类后缀：两个都作为候选标题试
        let name = song.get("name").and_then(|node| node.as_str()).unwrap_or("");
        let title = song.get("title").and_then(|node| node.as_str()).unwrap_or("");
        let artist = join_singers(song.get("singer"));
        let album = song
            .pointer("/album/name")
            .and_then(|node| node.as_str())
            .unwrap_or("");
        let duration_ms = seconds_to_ms(song.get("interval"));

        for candidate_title in [name, title] {
            if candidate_title.trim().is_empty() {
                continue;
            }
            out.push(Candidate {
                identity: mid.to_string(),
                title: candidate_title.to_string(),
                artist: artist.clone(),
                album: album.to_string(),
                duration_ms,
            });
        }
    }

    Ok(out)
}

fn join_singers(node: Option<&serde_json::Value>) -> String {
    node.and_then(|value| value.as_array())
        .map(|list| {
            list.iter()
                .filter_map(|item| item.get("name").and_then(|node| node.as_str()))
                .collect::<Vec<_>>()
                .join("/")
        })
        .unwrap_or_default()
}

/// QQ 搜索接口的 `interval` 单位是秒。
fn seconds_to_ms(node: Option<&serde_json::Value>) -> f64 {
    node.and_then(|value| value.as_f64())
        .map(|seconds| seconds * 1000.0)
        .unwrap_or(0.0)
}

pub fn fetch(candidate: &Candidate) -> Result<Option<RawLyrics>, HttpError> {
    let value = read_json(
        ureq::get("https://c.y.qq.com/lyric/fcgi-bin/fcg_query_lyric_new.fcg")
            .query("songmid", &candidate.identity)
            .query("format", "json")
            .query("g_tk", "5381")
            .query("inCharset", "utf8")
            .query("outCharset", "utf-8")
            .query("notice", "0")
            .query("platform", "yqq.json")
            .query("needNewCode", "0")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", "https://y.qq.com/portal/player.html")
            .call(),
    )?;

    let code = value.get("code").and_then(|node| node.as_i64()).unwrap_or(0);
    let retcode = value
        .get("retcode")
        .and_then(|node| node.as_i64())
        .unwrap_or(0);
    if code != 0 || retcode != 0 {
        return Ok(None);
    }

    let lyric_raw = value.get("lyric").and_then(|node| node.as_str()).unwrap_or("");

    let Some(text) = decode_payload(lyric_raw) else {
        return Ok(None);
    };
    if !has_time_tags(&text) {
        return Ok(None);
    }

    Ok(Some(RawLyrics {
        format: LyricFormat::Lrc,
        text,
        pure_music: false,
    }))
}

/// QQ 的 `lyric` 可能是明文，也可能是 base64；密文（QRC hex）直接放弃。
fn decode_payload(raw: &str) -> Option<String> {
    let trimmed = raw.trim();
    if trimmed.is_empty() || looks_hex(trimmed) {
        return None;
    }
    if trimmed.contains('[') {
        return Some(trimmed.to_string());
    }
    decode_base64(trimmed).filter(|text| !text.trim().is_empty())
}
