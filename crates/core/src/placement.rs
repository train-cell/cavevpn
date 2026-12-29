//! Where the window opens.
use serde::{Deserialize, Serialize};

pub const LEAST: (f64, f64) = (880.0, 600.0);
pub const FIRST: (f64, f64) = (1280.0, 800.0);

/// The usable part of a screen, in physical pixels.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct Screen {
    pub x: i32,
    pub y: i32,
    pub width: u32,
    pub height: u32,
    pub scale: f64,
}

/// Position in physical pixels, size in logical ones, so the window keeps its
/// apparent size on a screen with another density.
#[derive(Debug, Clone, Copy, PartialEq, Serialize, Deserialize)]
pub struct Place {
    pub x: i32,
    pub y: i32,
    pub width: f64,
    pub height: f64,
    pub maximized: bool,
}

/// The part of the title bar that must be visible to grab the window with.
const GRIP: (f64, f64) = (120.0, 32.0);

/// The smallest window a screen allows. Small screens get less than the usual
/// minimum instead of a window that does not fit.
pub fn least(screen: Screen) -> (f64, f64) {
    let (w, h) = logical(screen);
    (LEAST.0.min(w), LEAST.1.min(h))
}

fn logical(s: Screen) -> (f64, f64) {
    (f64::from(s.width) / s.scale, f64::from(s.height) / s.scale)
}

/// Uses the saved place only when it can still be reached on some screen.
/// Otherwise the window opens in the middle of the main one.
pub fn restore(saved: Option<Place>, screens: &[Screen], main: usize) -> Option<Place> {
    let main = *screens.get(main).or(screens.first())?;
    if let Some(saved) = saved.filter(sane) {
        if let Some(screen) = screens.iter().find(|s| reachable(saved, **s)) {
            let (width, height) = fit((saved.width, saved.height), *screen);
            return Some(Place {
                width,
                height,
                ..saved
            });
        }
    }
    let wanted = saved.filter(sane).map_or(FIRST, |s| (s.width, s.height));
    let (width, height) = fit(wanted, main);
    let middle = |start: i32, room: u32, size: f64| {
        start + ((f64::from(room) - size * main.scale) / 2.0).max(0.0) as i32
    };
    Some(Place {
        x: middle(main.x, main.width, width),
        y: middle(main.y, main.height, height),
        width,
        height,
        maximized: saved.is_some_and(|s| s.maximized),
    })
}

/// Where a window that exists already has to go to be seen again, for example
/// after its screen was unplugged while it was hidden. `None` leaves it alone.
pub fn back_in_sight(now: Place, screens: &[Screen], main: usize) -> Option<Place> {
    let seen = |s: &Screen| {
        if now.maximized {
            // Its edges may lie a little outside, so its middle decides.
            let middle = |start: i32, size: f64| f64::from(start) + size * s.scale / 2.0;
            let (x, y) = (middle(now.x, now.width), middle(now.y, now.height));
            (f64::from(s.x)..f64::from(s.x) + f64::from(s.width)).contains(&x)
                && (f64::from(s.y)..f64::from(s.y) + f64::from(s.height)).contains(&y)
        } else {
            reachable(now, *s)
        }
    };
    if screens.iter().any(seen) {
        return None;
    }
    // A place nobody can reach always ends in the middle of the main screen.
    restore(Some(Place { x: i32::MAX, ..now }), screens, main)
}

fn sane(p: &Place) -> bool {
    let size = |v: f64| v.is_finite() && (1.0..100_000.0).contains(&v);
    size(p.width) && size(p.height)
}

fn fit(size: (f64, f64), screen: Screen) -> (f64, f64) {
    let (w, h) = logical(screen);
    let (least_w, least_h) = least(screen);
    (size.0.clamp(least_w, w), size.1.clamp(least_h, h))
}

fn reachable(p: Place, s: Screen) -> bool {
    let (px, py) = (f64::from(p.x), f64::from(p.y));
    let (sx, sy) = (f64::from(s.x), f64::from(s.y));
    let across = (px + p.width * s.scale).min(sx + f64::from(s.width)) - px.max(sx);
    // The top edge itself has to be on the screen; a window whose title bar is
    // above it cannot be moved.
    let top = py + 1.0 >= sy && py + GRIP.1 * s.scale <= sy + f64::from(s.height);
    across >= GRIP.0 * s.scale && top
}

#[cfg(test)]
mod tests {
    use super::*;

    const LAPTOP: Screen = Screen {
        x: 0,
        y: 25,
        width: 1440,
        height: 875,
        scale: 1.0,
    };
    const BIG: Screen = Screen {
        x: 1440,
        y: 0,
        width: 5120,
        height: 2880,
        scale: 2.0,
    };

    fn place(x: i32, y: i32) -> Place {
        Place {
            x,
            y,
            width: 1000.0,
            height: 700.0,
            maximized: false,
        }
    }

    #[test]
    fn a_window_on_a_removed_screen_comes_back_in_sight() {
        let away = place(3000, 300);
        assert_eq!(restore(Some(away), &[LAPTOP, BIG], 0), Some(away));
        let home = restore(Some(away), &[LAPTOP], 0).unwrap();
        assert_eq!((home.width, home.height), (1000.0, 700.0));
        assert_eq!((home.x, home.y), (220, 112));
    }

    #[test]
    fn a_window_that_can_still_be_grabbed_stays_where_it_was() {
        for p in [place(-800, 25), place(1300, 400), place(200, 860)] {
            assert_eq!(restore(Some(p), &[LAPTOP], 0), Some(p));
        }
        for p in [
            place(-950, 100),
            place(1400, 100),
            place(200, 890),
            place(200, -300),
        ] {
            let moved = restore(Some(p), &[LAPTOP], 0).unwrap();
            assert_ne!((moved.x, moved.y), (p.x, p.y));
        }
    }

    #[test]
    fn a_hidden_window_whose_screen_is_gone_comes_back_in_sight() {
        let away = place(3000, 300);
        assert_eq!(back_in_sight(away, &[LAPTOP, BIG], 0), None);
        let home = back_in_sight(away, &[LAPTOP], 0).unwrap();
        assert_eq!((home.x, home.y), (220, 112));
        assert_eq!((home.width, home.height), (1000.0, 700.0));
        assert_eq!(back_in_sight(home, &[LAPTOP], 0), None);
        assert_eq!(back_in_sight(away, &[], 0), None);

        // Windows puts the edges of a maximized window outside the screen.
        let full = |x, y, width, height| Place {
            x,
            y,
            width,
            height,
            maximized: true,
        };
        assert_eq!(
            back_in_sight(full(-8, 17, 1456.0, 891.0), &[LAPTOP], 0),
            None
        );
        let home = back_in_sight(full(1432, -8, 2568.0, 1448.0), &[LAPTOP], 0).unwrap();
        assert!(home.maximized && home.x >= 0 && home.y >= 25, "{home:?}");
        assert!(home.width <= 1440.0 && home.height <= 875.0, "{home:?}");
    }

    #[test]
    fn the_first_start_and_damaged_numbers_open_in_the_middle() {
        let first = restore(None, &[BIG], 0).unwrap();
        assert_eq!((first.width, first.height), FIRST);
        assert_eq!(first.x, 1440 + (5120 - 2560) / 2);
        let broken = Place {
            width: f64::NAN,
            ..place(100, 100)
        };
        assert_eq!(restore(Some(broken), &[BIG], 0).unwrap().width, FIRST.0);
        assert_eq!(restore(None, &[], 0), None);
    }

    #[test]
    fn a_small_screen_gets_a_window_that_fits() {
        let small = Screen {
            x: 0,
            y: 0,
            width: 800,
            height: 560,
            scale: 1.0,
        };
        let p = restore(Some(place(0, 0)), &[small], 0).unwrap();
        assert_eq!((p.width, p.height), (800.0, 560.0));
        assert_eq!(least(small), (800.0, 560.0));
        assert_eq!(least(LAPTOP), LEAST);
    }
}
