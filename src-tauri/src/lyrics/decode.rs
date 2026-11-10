//! 文本解码：把歌词文件 / 接口返回的字节还原成 UTF-8 字符串。
//!
//! 中文 LRC 常见 UTF-8（含 BOM）、UTF-16 与 GBK 三类，解析前必须先落成同一种编码，
//! 否则时间标签以外的正文会变成乱码（而且看起来很像「歌词对不上」）。

use base64::Engine;

/// 按 BOM / 编码嗅探解码；失败时退化为「替换非法字节的 UTF-8」。
pub fn decode_bytes(bytes: &[u8]) -> String {
    if bytes.len() >= 3 && bytes[0] == 0xef && bytes[1] == 0xbb && bytes[2] == 0xbf {
        return decode_with(&bytes[3..], encoding_rs::UTF_8);
    }
    if bytes.len() >= 2 && bytes[0] == 0xff && bytes[1] == 0xfe {
        return decode_with(&bytes[2..], encoding_rs::UTF_16LE);
    }
    if bytes.len() >= 2 && bytes[0] == 0xfe && bytes[1] == 0xff {
        return decode_with(&bytes[2..], encoding_rs::UTF_16BE);
    }

    // 没有 BOM：先严格按 UTF-8 解，失败再按 GB18030（GBK 超集）解
    if let Ok(text) = std::str::from_utf8(bytes) {
        return text.to_string();
    }
    decode_with(bytes, encoding_rs::GB18030)
}

fn decode_with(bytes: &[u8], encoding: &'static encoding_rs::Encoding) -> String {
    let (text, _, _) = encoding.decode(bytes);
    text.into_owned()
}

/// 解码 base64 文本（QQ 音乐的歌词与翻译都是 base64）。
pub fn decode_base64(text: &str) -> Option<String> {
    let trimmed = text.trim();
    if trimmed.is_empty() {
        return None;
    }
    let bytes = base64::engine::general_purpose::STANDARD
        .decode(trimmed)
        .or_else(|_| base64::engine::general_purpose::STANDARD_NO_PAD.decode(trimmed))
        .ok()?;
    Some(decode_bytes(&bytes))
}

/// 文本是否整体是十六进制（QQ 的新接口有时直接给密文）。
pub fn looks_hex(text: &str) -> bool {
    let trimmed = text.trim();
    !trimmed.is_empty()
        && trimmed.len() % 2 == 0
        && trimmed.chars().all(|ch| ch.is_ascii_hexdigit())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn decodes_utf8_and_gbk() {
        assert_eq!(decode_bytes("夜曲".as_bytes()), "夜曲");

        // GBK 编码的「夜曲」
        let gbk = [0xd2, 0xb9, 0xc7, 0xfa];
        assert_eq!(decode_bytes(&gbk), "夜曲");

        let mut with_bom = vec![0xef, 0xbb, 0xbf];
        with_bom.extend_from_slice("晴天".as_bytes());
        assert_eq!(decode_bytes(&with_bom), "晴天");
    }

    #[test]
    fn decodes_base64_lyrics() {
        let encoded = base64::engine::general_purpose::STANDARD.encode("[00:01.00]夜曲");
        assert_eq!(decode_base64(&encoded).as_deref(), Some("[00:01.00]夜曲"));
    }
}
