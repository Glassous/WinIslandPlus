//! 歌词数据模型：解析结果（文档）与推送给前端的快照共用同一套行 / 音节结构。
//!
//! 设计要点（参考 TaskbarLyrics 的 `ParsedLyrics` / `LyricDisplayFrame`）：
//! - 时间一律毫秒（f64），行有起止时间，句内进度才有意义；
//! - 音节（syllable）是可选的逐字时间轴，缺失时由解析器按文字宽度合成；
//! - 翻译挂在行上，不与正文混成一行；
//! - 数据可序列化，既能进磁盘缓存，也能直接作为事件载荷。

use serde::{Deserialize, Serialize};

/// 解析器版本：解析算法或模型结构变化时递增，磁盘缓存随之整体失效。
pub const PARSER_VERSION: u32 = 2;

/// 歌词来源。
#[derive(Serialize, Deserialize, Clone, Copy, PartialEq, Eq, Debug)]
#[serde(rename_all = "lowercase")]
pub enum LyricsProvider {
    Qq,
    Netease,
    Lrclib,
    Local,
}

impl LyricsProvider {
    pub fn label(self) -> &'static str {
        match self {
            Self::Qq => "qq",
            Self::Netease => "netease",
            Self::Lrclib => "lrclib",
            Self::Local => "local",
        }
    }

    /// 可信度顺序：数值越小越优先（本地文件由用户自己放，排在在线源之前判断）。
    pub fn trust_rank(self) -> u8 {
        match self {
            Self::Local => 0,
            Self::Qq => 1,
            Self::Netease => 2,
            Self::Lrclib => 3,
        }
    }
}

/// 时间轴精度。
#[derive(Serialize, Deserialize, Clone, Copy, PartialEq, Eq, Debug, Default)]
#[serde(rename_all = "lowercase")]
pub enum LyricsTiming {
    /// 没有可用时间轴。
    #[default]
    None,
    /// 只有行级时间。
    Line,
    /// 有逐字 / 逐词时间。
    Word,
}

/// 句内的一段文字及其时间（逐字高亮用）。
#[derive(Serialize, Deserialize, Clone, Debug)]
#[serde(rename_all = "PascalCase")]
pub struct LyricSyllable {
    pub text: String,
    pub start_ms: f64,
    pub end_ms: f64,
    /// true 表示时间由行级时间按文字宽度均摊合成，仅用于视觉上的逐字推进。
    pub synthetic: bool,
}

/// 一句歌词。
#[derive(Serialize, Deserialize, Clone, Debug)]
#[serde(rename_all = "PascalCase")]
pub struct LyricLine {
    pub start_ms: f64,
    pub end_ms: f64,
    /// 正文；空串表示间奏（前端显示音符）。
    pub text: String,
    /// 逐字时间轴；空数组表示只有行级时间（前端按行线性推进）。
    pub syllables: Vec<LyricSyllable>,
    /// 是否间奏 / 纯音乐占位。
    pub interlude: bool,
}

impl LyricLine {
    pub fn new(start_ms: f64, text: String) -> Self {
        Self {
            start_ms,
            end_ms: start_ms,
            text,
            syllables: Vec::new(),
            interlude: false,
        }
    }
}

/// 一份解析完成的歌词文档。
#[derive(Serialize, Deserialize, Clone, Debug, Default)]
#[serde(rename_all = "PascalCase")]
pub struct LyricDocument {
    pub lines: Vec<LyricLine>,
    pub timing: LyricsTiming,
    pub pure_music: bool,
}

impl LyricDocument {
    pub fn is_empty(&self) -> bool {
        self.lines.is_empty()
    }
}

/// 检索用的曲目身份（来自 SMTC）。
#[derive(Clone, Debug, Default)]
pub struct TrackQuery {
    pub title: String,
    pub artist: String,
    pub album: String,
    pub duration_ms: f64,
}

/// 一组检索条件（由原始身份派生出的变体）。
#[derive(Clone, Debug)]
pub struct QueryVariant {
    pub title: String,
    pub artist: String,
    pub album: String,
    pub duration_ms: f64,
}

/// 某个来源返回的候选曲目。
#[derive(Clone, Debug)]
pub struct Candidate {
    /// 取歌词用的标识（QQ 的 songmid / 网易云的 id / LRCLIB 的 id）。
    pub identity: String,
    pub title: String,
    pub artist: String,
    pub album: String,
    pub duration_ms: f64,
}

/// 原始歌词载荷格式。
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum LyricFormat {
    /// 普通 / 增强 LRC。
    Lrc,
    /// 网易云逐字歌词（`[start,dur](start,dur,0)字`）。
    Yrc,
}

/// 来源取回的原始文本（未解析）。
#[derive(Clone, Debug)]
pub struct RawLyrics {
    pub format: LyricFormat,
    pub text: String,
    pub pure_music: bool,
}

/// 一个来源成功解析出的结果。
#[derive(Clone, Debug)]
pub struct ResolvedLyrics {
    pub provider: LyricsProvider,
    pub doc: LyricDocument,
    pub score: f64,
    pub matched_title: String,
    pub matched_artist: String,
}

/// 推送给前端的歌词快照（与 `src/common/types.ts` 的 `LyricsSnapshot` 逐字段对应）。
#[derive(Serialize, Clone, Debug)]
#[serde(rename_all = "PascalCase")]
pub struct LyricsSnapshot {
    pub title: String,
    pub artist: String,
    pub album_title: String,
    /// 命中来源；无歌词时为 None。
    pub provider: Option<LyricsProvider>,
    /// 时间轴行；空数组表示没有可用歌词。
    pub lines: Vec<LyricLine>,
    pub timing: LyricsTiming,
    pub pure_music: bool,
    /// 该曲目保存的偏移（毫秒，正值让歌词提前）。
    pub offset_ms: f64,
    pub duration_ms: f64,
    /// 命中的远端曲名 / 歌手（排查「为什么是这句」用，前端只在需要时展示）。
    pub matched_title: String,
    pub matched_artist: String,
    /// 是否来自本地磁盘缓存。
    pub cached: bool,
}

/// 偏移微调的状态（设置窗口展示 / 调整用）。
#[derive(Serialize, Clone, Debug)]
#[serde(rename_all = "PascalCase")]
pub struct LyricOffsetStatus {
    pub available: bool,
    pub title: String,
    pub artist: String,
    pub offset_ms: f64,
    pub provider: Option<LyricsProvider>,
}
