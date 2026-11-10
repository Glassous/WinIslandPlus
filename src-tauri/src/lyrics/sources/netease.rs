//! 网易云音乐：搜索选 id，再取歌词。
//!
//! 优先取逐字歌词 `yrc`，没有才退回普通 LRC。
//! 逐字歌词是这套系统里「真·逐字高亮」的主要来源，中文曲目命中率很高。

use crate::lyrics::http::{has_time_tags, read_json, HttpError, REQUEST_TIMEOUT, USER_AGENT};
use crate::lyrics::model::{Candidate, LyricFormat, QueryVariant, RawLyrics};

const REFERER: &str = "https://music.163.com";
const COOKIE: &str = "os=pc; appver=2.0.2";

pub fn search(variant: &QueryVariant) -> Result<Vec<Candidate>, HttpError> {
    let keyword = if variant.artist.trim().is_empty() {
        variant.title.clone()
    } else {
        format!("{} {}", variant.title, variant.artist)
    };

    let value = read_json(
        ureq::post("https://music.163.com/api/search/get")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", REFERER)
            .set("Cookie", COOKIE)
            .send_form(&[
                ("s", keyword.as_str()),
                ("type", "1"),
                ("offset", "0"),
                ("limit", "10"),
            ]),
    )?;

    let Some(songs) = value.pointer("/result/songs").and_then(|node| node.as_array()) else {
        return Ok(Vec::new());
    };

    let mut out = Vec::with_capacity(songs.len());
    for song in songs {
        let Some(id) = song.get("id").and_then(|node| node.as_i64()) else {
            continue;
        };

        let title = song.get("name").and_then(|node| node.as_str()).unwrap_or("");
        if title.trim().is_empty() {
            continue;
        }

        let artist = song
            .get("artists")
            .and_then(|node| node.as_array())
            .map(|list| {
                list.iter()
                    .filter_map(|item| item.get("name").and_then(|node| node.as_str()))
                    .collect::<Vec<_>>()
                    .join("/")
            })
            .unwrap_or_default();
        let album = song
            .pointer("/album/name")
            .and_then(|node| node.as_str())
            .unwrap_or("");
        let duration_ms = song.get("duration").and_then(|node| node.as_f64()).unwrap_or(0.0);

        out.push(Candidate {
            identity: id.to_string(),
            title: title.to_string(),
            artist,
            album: album.to_string(),
            duration_ms,
        });
    }

    Ok(out)
}

pub fn fetch(candidate: &Candidate) -> Result<Option<RawLyrics>, HttpError> {
    // 逐字接口：yrc / ytlyric
    let value = read_json(
        ureq::get("https://music.163.com/api/song/lyric/v1")
            .query("id", &candidate.identity)
            .query("cp", "false")
            .query("lv", "0")
            .query("kv", "0")
            .query("tv", "0")
            .query("rv", "0")
            .query("yv", "0")
            .query("ytv", "0")
            .query("yrv", "0")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", REFERER)
            .set("Cookie", COOKIE)
            .call(),
    )?;

    let pure_music = value
        .get("pureMusic")
        .and_then(|node| node.as_bool())
        .unwrap_or(false)
        || value
            .get("nolyric")
            .and_then(|node| node.as_bool())
            .unwrap_or(false);

    let yrc = value.pointer("/yrc/lyric").and_then(|node| node.as_str()).unwrap_or("");
    if !yrc.trim().is_empty() && has_time_tags(yrc) {
        return Ok(Some(RawLyrics {
            format: LyricFormat::Yrc,
            text: yrc.to_string(),
            pure_music,
        }));
    }

    let lrc = value.pointer("/lrc/lyric").and_then(|node| node.as_str()).unwrap_or("");
    if !lrc.trim().is_empty() && has_time_tags(lrc) {
        return Ok(Some(RawLyrics {
            format: LyricFormat::Lrc,
            text: lrc.to_string(),
            pure_music,
        }));
    }

    // 个别曲目只在旧接口里有歌词
    lookup_legacy(&candidate.identity, pure_music)
}

fn lookup_legacy(id: &str, pure_music: bool) -> Result<Option<RawLyrics>, HttpError> {
    let value = read_json(
        ureq::get("https://music.163.com/api/song/lyric")
            .query("id", id)
            .query("lv", "-1")
            .query("kv", "-1")
            .query("tv", "-1")
            .timeout(REQUEST_TIMEOUT)
            .set("User-Agent", USER_AGENT)
            .set("Referer", REFERER)
            .set("Cookie", COOKIE)
            .call(),
    )?;

    let lrc = value.pointer("/lrc/lyric").and_then(|node| node.as_str()).unwrap_or("");
    if lrc.trim().is_empty() || !has_time_tags(lrc) {
        return Ok(None);
    }

    Ok(Some(RawLyrics {
        format: LyricFormat::Lrc,
        text: lrc.to_string(),
        pure_music,
    }))
}
