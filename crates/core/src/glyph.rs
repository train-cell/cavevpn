//! Draws the tray symbol. A cave opening holds a sign that differs in shape
//! for every state, so nobody has to tell colors apart.
use crate::tray::Mark;

/// How the symbol sits on the panel of the system.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Ground {
    /// Black on transparent. macOS colors it to fit the menu bar.
    Template,
    /// On its own dark tile, readable on light and dark panels.
    Tile,
}

const TILE: [u8; 3] = [0x0f, 0x27, 0x40];
const LIGHT: [u8; 3] = [0xf6, 0xfa, 0xff];

/// Returns `size` x `size` pixels as RGBA.
pub fn draw(mark: Mark, size: u32, ground: Ground) -> Vec<u8> {
    const FINE: u32 = 4;
    let mut pixels = Vec::with_capacity((size * size * 4) as usize);
    let share = |hits: u32| hits as f32 / (FINE * FINE) as f32;
    for y in 0..size {
        for x in 0..size {
            let (mut ink, mut tile) = (0, 0);
            for sub in 0..FINE * FINE {
                let at = |p: u32, s: u32| (p as f32 + (s as f32 + 0.5) / FINE as f32) / size as f32;
                let (px, py) = (at(x, sub % FINE), at(y, sub / FINE));
                match ground {
                    Ground::Template => ink += u32::from(covers(mark, px, py)),
                    Ground::Tile => {
                        tile += u32::from(rounded(px, py, 0.5, 0.5, 0.5, 0.5, 0.2) <= 0.0);
                        let grow = |v: f32| (v - 0.5) / 0.8 + 0.5;
                        ink += u32::from(covers(mark, grow(px), grow(py)));
                    }
                }
            }
            match ground {
                Ground::Template => {
                    pixels.extend([0, 0, 0, (share(ink) * 255.0).round() as u8]);
                }
                Ground::Tile => {
                    let k = share(ink);
                    pixels.extend((0..3).map(|c| {
                        let (from, to) = (f32::from(TILE[c]), f32::from(LIGHT[c]));
                        (from + (to - from) * k).round() as u8
                    }));
                    pixels.push((share(tile) * 255.0).round() as u8);
                }
            }
        }
    }
    pixels
}

/// Signed distance to a box with rounded corners, negative inside.
fn rounded(x: f32, y: f32, cx: f32, cy: f32, w: f32, h: f32, r: f32) -> f32 {
    let dx = (x - cx).abs() - w + r;
    let dy = (y - cy).abs() - h + r;
    dx.max(dy).min(0.0) + dx.max(0.0).hypot(dy.max(0.0)) - r
}

/// Signed distance to a stroke between two points.
fn line(x: f32, y: f32, a: (f32, f32), b: (f32, f32), half: f32) -> f32 {
    let (ux, uy) = (b.0 - a.0, b.1 - a.1);
    let along = (((x - a.0) * ux + (y - a.1) * uy) / (ux * ux + uy * uy)).clamp(0.0, 1.0);
    (x - a.0 - along * ux).hypot(y - a.1 - along * uy) - half
}

fn dot(x: f32, y: f32, at: (f32, f32), r: f32) -> f32 {
    (x - at.0).hypot(y - at.1) - r
}

/// The cave: a round roof on straight walls, open to the ground.
fn cave(x: f32, y: f32) -> f32 {
    const R: f32 = 0.38;
    if y < 0.46 {
        (x - 0.5).hypot(y - 0.46) - R
    } else {
        ((x - 0.5).abs() - R).max(y - 0.94)
    }
}

fn covers(mark: Mark, x: f32, y: f32) -> bool {
    const WALL: f32 = 0.09;
    let shape = cave(x, y);
    let inside = shape <= 0.0;
    let wall = inside && (shape > -WALL || y > 0.94 - WALL);
    let half = 0.05;
    let sign = match mark {
        Mark::Off => f32::MAX,
        Mark::Filters => line(x, y, (0.34, 0.46), (0.66, 0.46), half).min(line(
            x,
            y,
            (0.42, 0.64),
            (0.58, 0.64),
            half,
        )),
        Mark::Working => dot(x, y, (0.32, 0.56), 0.065)
            .min(dot(x, y, (0.5, 0.56), 0.065))
            .min(dot(x, y, (0.68, 0.56), 0.065)),
        Mark::Active => line(x, y, (0.33, 0.54), (0.46, 0.67), 0.06).min(line(
            x,
            y,
            (0.46, 0.67),
            (0.68, 0.4),
            0.06,
        )),
        Mark::Limited => {
            line(x, y, (0.5, 0.32), (0.5, 0.56), 0.055).min(dot(x, y, (0.5, 0.72), 0.065))
        }
        Mark::Blocked => line(x, y, (0.37, 0.4), (0.63, 0.68), 0.06).min(line(
            x,
            y,
            (0.63, 0.4),
            (0.37, 0.68),
            0.06,
        )),
        Mark::Unknown => line(x, y, (0.12, 0.88), (0.88, 0.12), half),
    };
    match mark {
        // Certain states are solid with the sign cut out.
        Mark::Active | Mark::Blocked => inside && sign > 0.0,
        // The stroke across everything needs a gap to stay visible.
        Mark::Unknown => (wall && sign > 0.06) || sign <= 0.0,
        _ => wall || sign <= 0.0,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const ALL: [Mark; 7] = [
        Mark::Off,
        Mark::Filters,
        Mark::Working,
        Mark::Active,
        Mark::Limited,
        Mark::Blocked,
        Mark::Unknown,
    ];

    #[test]
    fn every_state_has_its_own_shape_at_the_smallest_size() {
        for ground in [Ground::Template, Ground::Tile] {
            let drawn: Vec<Vec<u8>> = ALL.iter().map(|m| draw(*m, 16, ground)).collect();
            for (i, a) in drawn.iter().enumerate() {
                assert_eq!(a.len(), 16 * 16 * 4);
                for b in &drawn[i + 1..] {
                    // Clearly different pixels, not just softer edges.
                    let differs = a.iter().zip(b).filter(|(p, q)| p.abs_diff(**q) > 100);
                    assert!(differs.count() >= 6);
                }
            }
        }
    }
}
