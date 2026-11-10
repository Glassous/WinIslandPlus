//! 胶囊态 / 展开态的尺寸几何（DIP）。
//!
//! 与前端 `src/common/metrics.ts` 保持逐值一致；后端用它决定窗口尺寸与落位。

use serde::{Deserialize, Serialize};

#[derive(Serialize, Deserialize, Clone, Copy, Debug, PartialEq, Eq, Default)]
pub enum IslandSizePreset {
    Small,
    #[default]
    Medium,
    Large,
    Custom,
}

#[derive(Serialize, Deserialize, Clone, Copy, Debug)]
#[serde(rename_all = "PascalCase")]
pub struct IslandMetrics {
    pub pill_width: f64,
    pub pill_height: f64,
    pub card_width: f64,
    pub card_height: f64,
    pub pill_corner: f64,
    pub card_corner: f64,
}

/// 胶囊行与卡片行之间的间距（DIP）。
///
/// 与 `src/common/metrics.ts` 的 `ROW_GAP` 保持一致：展开的卡片长在「胶囊行的下一行」，
/// 两行之间的这一条始终透明并参与形状命中判定（判定按两块实际形状分别计算）。
pub const ROW_GAP: f64 = 8.0;

/// 岛窗比卡片宽出的透明宽度合计（DIP），**左右各占一半**。
///
/// 胶囊切到「歌词」样式时以中心为基准向两边对称生长，窗口必须比卡片更宽，
/// 否则歌词会被窗口边缘裁掉。这两条区域完全透明、不参与形状命中（照常点击穿透），
/// 只有真的出现长歌词时才会有内容落进去，因此不影响平时的手感与观感。
pub const PILL_LYRIC_SLACK: f64 = 260.0;

impl IslandMetrics {
    /// 胶囊固定为 2:1（宽度是高度的两倍）；展开态约 1.8:1。
    pub fn for_preset(preset: IslandSizePreset, custom_width: f64) -> Self {
        match preset {
            IslandSizePreset::Small => Self {
                pill_width: 64.0,
                pill_height: 32.0,
                card_width: 300.0,
                card_height: 170.0,
                pill_corner: 16.0,
                card_corner: 26.0,
            },
            IslandSizePreset::Large => Self {
                pill_width: 76.0,
                pill_height: 38.0,
                card_width: 380.0,
                card_height: 178.0,
                pill_corner: 19.0,
                card_corner: 30.0,
            },
            IslandSizePreset::Custom => Self::from_custom(custom_width),
            IslandSizePreset::Medium => Self {
                pill_width: 68.0,
                pill_height: 34.0,
                card_width: 336.0,
                card_height: 170.0,
                pill_corner: 17.0,
                card_corner: 28.0,
            },
        }
    }

    fn from_custom(width: f64) -> Self {
        let width = if width.is_finite() {
            width.clamp(60.0, 96.0)
        } else {
            68.0
        };

        let pill_height = width / 2.0;
        let card_width = (width * 4.9).clamp(300.0, 420.0);
        let card_height = (card_width * 0.50).clamp(170.0, 210.0);

        Self {
            pill_width: width,
            pill_height,
            card_width,
            card_height,
            pill_corner: pill_height / 2.0,
            card_corner: (card_height * 0.15).clamp(22.0, 32.0),
        }
    }

    /// 岛窗高度：胶囊行 + 间距 + 卡片行。
    ///
    /// 两个岛面（媒体 / dsh）各自在自己的行里生长，窗口尺寸因此恒定，
    /// 展开 / 收起只改变内部形状，不会出现「窗口先放大、内容后跟上」的空白帧。
    pub fn window_height(&self) -> f64 {
        self.pill_height + ROW_GAP + self.card_height
    }

    /// 岛窗宽度：卡片宽 + 两侧歌词预留区（见 [`PILL_LYRIC_SLACK`]，卡片在窗口内居中）。
    pub fn window_width(&self) -> f64 {
        self.card_width + PILL_LYRIC_SLACK
    }
}
