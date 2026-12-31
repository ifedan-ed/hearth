//! lottie: an animated sticker drawn from a Lottie animation and written
//! as an animated WebP, so every browser and phone shows it as a plain
//! picture and nothing needs a Lottie player (docs/decisions.md, "Talk:
//! sticker packs from Telegram").
//!
//! The animation is someone else's file (a Telegram .tgs, unpacked by the
//! caller), so everything about it is bounded before and while it is
//! drawn: the size of its JSON (the job's input is read whole, so the
//! caller's limit on the file is the limit), its canvas, its length in
//! seconds, the frames drawn, the pixels of each and the bytes written.
//! The time is the process's limit from outside.
//!
//! The drawing is ThorVG's (thorvg.org, MIT), built by native.sh with its
//! software renderer and its Lottie reader alone: no file access (an
//! animation cannot name a picture or font on the disk), no expressions
//! (the JavaScript some Lottie files carry is never run), no threads.
//! ThorVG is linked statically (build.rs) and called through its C API,
//! whose few functions used here are declared below by hand.

use std::ffi::{c_char, c_float, c_uint, c_void};

use anyhow::{Context, Result, bail};
use serde::Deserialize;

/// What the caller allows one animation.
#[derive(Deserialize, Clone, Copy)]
#[serde(deny_unknown_fields)]
pub struct Spec {
    /// The longer side of the result, in pixels (16 to 512): the
    /// animation is scaled to fit, keeping its proportions.
    pub max_side: u32,
    /// Frames drawn per second of the animation (1 to 60).
    pub fps: u32,
    /// The most frames drawn (1 to 300); a longer animation at `fps` is
    /// drawn with fewer frames a second, never cut short.
    pub max_frames: u32,
    /// The longest animation accepted, in seconds.
    pub max_seconds: f32,
    /// The most bytes the WebP may have: the quality is lowered to fit,
    /// and an animation that fits at no quality is refused.
    pub max_bytes: u64,
    /// The WebP quality tried first (1 to 100).
    pub quality: u8,
}

/// The animated WebP made.
pub struct Animated {
    pub w: u32,
    pub h: u32,
    pub frames: u32,
    pub quality: u8,
    pub bytes: Vec<u8>,
}

/// The largest canvas an animation may declare (Telegram's are 512).
const MAX_CANVAS: f64 = 4096.0;

/// What of a Lottie file is read before it reaches the renderer: its
/// canvas, frame rate and first and last frame. Everything else is
/// skipped (serde_json refuses nesting deeper than 128 levels, so a file
/// built to exhaust the stack is refused here, not in the renderer).
#[derive(Deserialize)]
struct Head {
    w: f64,
    h: f64,
    fr: f64,
    ip: f64,
    op: f64,
    layers: Vec<serde::de::IgnoredAny>,
}

/// The size the animation is drawn at and its length in seconds, from its
/// own header, checked against the caller's bounds.
fn plan(json: &[u8], spec: &Spec) -> Result<(u32, u32, f64)> {
    if !(16..=512).contains(&spec.max_side) || !(1..=60).contains(&spec.fps) || !(1..=300).contains(&spec.max_frames) || !(1..=100).contains(&spec.quality) {
        bail!("the sticker settings are out of range");
    }
    let head: Head = serde_json::from_slice(json).context("the file is not a Lottie animation")?;
    let sane = |v: f64| v.is_finite();
    if ![head.w, head.h, head.fr, head.ip, head.op].into_iter().all(sane) {
        bail!("the animation's header is not valid");
    }
    if head.w < 1.0 || head.h < 1.0 || head.w > MAX_CANVAS || head.h > MAX_CANVAS {
        bail!("the animation's canvas is {}x{}; at most {MAX_CANVAS}", head.w, head.h);
    }
    if head.fr < 1.0 || head.fr > 120.0 || head.op <= head.ip {
        bail!("the animation's timing is not valid");
    }
    if head.layers.is_empty() {
        bail!("the animation has nothing to draw");
    }
    let seconds = (head.op - head.ip) / head.fr;
    if seconds > spec.max_seconds as f64 {
        bail!("the animation runs {seconds:.1} s; at most {} s", spec.max_seconds);
    }
    let k = (spec.max_side as f64 / head.w.max(head.h)).min(1.0);
    let side = |v: f64| ((v * k).round() as u32).clamp(1, spec.max_side);
    Ok((side(head.w), side(head.h), seconds))
}

/// convert draws the animation and writes it as an animated WebP that
/// loops for ever.
pub fn convert(json: &[u8], spec: &Spec) -> Result<Animated> {
    let (w, h, seconds) = plan(json, spec)?;
    let wanted = (seconds * spec.fps as f64).ceil() as u32;
    let count = wanted.clamp(1, spec.max_frames);
    let frames = draw(json, w, h, count)?;
    // Each frame is shown for the same time; the whole keeps the
    // animation's own length.
    let step_ms = seconds * 1000.0 / count as f64;
    let mut quality = spec.quality;
    loop {
        let bytes = encode(&frames, w, h, step_ms, quality)?;
        if bytes.len() as u64 <= spec.max_bytes {
            return Ok(Animated { w, h, frames: count, quality, bytes });
        }
        if quality <= 30 {
            bail!("the animation is {} bytes as a WebP; at most {}", bytes.len(), spec.max_bytes);
        }
        quality = quality.saturating_sub(25).max(30);
    }
}

/// encode writes the frames as one animated WebP. Lossy with the alpha
/// kept exact (libwebp's default), method 3 as the still pictures use.
fn encode(frames: &[Vec<u8>], w: u32, h: u32, step_ms: f64, quality: u8) -> Result<Vec<u8>> {
    let mut cfg = webp::WebPConfig::new().map_err(|_| anyhow::anyhow!("WebP settings"))?;
    cfg.lossless = 0;
    cfg.quality = quality as f32;
    cfg.method = 3;
    let mut enc = webp::AnimEncoder::new(w, h, &cfg);
    enc.set_loop_count(0);
    for (i, px) in frames.iter().enumerate() {
        // The time a frame starts; the last one is shown as long as the
        // others (the encoder gives a last frame with no end the average
        // of those before it).
        enc.add_frame(webp::AnimFrame::from_rgba(px, w, h, (i as f64 * step_ms).round() as i32));
    }
    let out = enc.try_encode().map_err(|e| anyhow::anyhow!("writing the animated WebP: {e:?}"))?;
    Ok(out.to_vec())
}

// ThorVG's C API (thorvg_capi.h, version 1.1), the functions used here.
// Every one returns Tvg_Result: 0 for success.
unsafe extern "C" {
    fn tvg_engine_init(threads: c_uint) -> c_uint;
    fn tvg_engine_version(major: *mut u32, minor: *mut u32, micro: *mut u32, version: *mut *const c_char) -> c_uint;
    fn tvg_swcanvas_create(option: c_uint) -> *mut c_void;
    fn tvg_swcanvas_set_target(canvas: *mut c_void, buffer: *mut u32, stride: u32, w: u32, h: u32, colorspace: c_uint) -> c_uint;
    fn tvg_canvas_add(canvas: *mut c_void, paint: *mut c_void) -> c_uint;
    fn tvg_canvas_update(canvas: *mut c_void) -> c_uint;
    fn tvg_canvas_draw(canvas: *mut c_void, clear: bool) -> c_uint;
    fn tvg_canvas_sync(canvas: *mut c_void) -> c_uint;
    fn tvg_picture_load_data(picture: *mut c_void, data: *const c_char, size: u32, mimetype: *const c_char, rpath: *const c_char, copy: bool) -> c_uint;
    fn tvg_picture_set_size(picture: *mut c_void, w: c_float, h: c_float) -> c_uint;
    fn tvg_animation_new() -> *mut c_void;
    fn tvg_animation_get_picture(animation: *mut c_void) -> *mut c_void;
    fn tvg_animation_set_frame(animation: *mut c_void, no: c_float) -> c_uint;
    fn tvg_animation_get_total_frame(animation: *mut c_void, count: *mut c_float) -> c_uint;
}

/// TVG_ENGINE_OPTION_DEFAULT and TVG_COLORSPACE_ABGR8888S: a pixel is
/// one 32-bit word with alpha in its top byte and red in its lowest, not
/// premultiplied, which on this (little-endian) machine is the bytes
/// red, green, blue, alpha that the rest of the engine uses.
const ENGINE_DEFAULT: c_uint = 1;
const ABGR8888S: c_uint = 2;

/// ThorVG's version as built in ("1.1.4"), for `hearth-image version`.
pub fn renderer_version() -> String {
    let (mut major, mut minor, mut micro) = (0u32, 0u32, 0u32);
    let mut text: *const c_char = std::ptr::null();
    // SAFETY: the numbers and the text's address are written into our
    // own variables (ThorVG fills the numbers only when asked for the
    // text too); the text itself is not read.
    unsafe { tvg_engine_version(&mut major, &mut minor, &mut micro, &mut text) };
    format!("{major}.{minor}.{micro}")
}

fn held(result: c_uint, what: &str) -> Result<()> {
    if result != 0 {
        bail!("{what} (the renderer answered {result})");
    }
    Ok(())
}

/// draw renders `count` frames, spread evenly over the animation, each
/// w x h RGBA on a transparent ground.
///
/// Nothing ThorVG made is released: the process does one job and ends,
/// and the order ThorVG wants its objects released in (a picture owned
/// by its animation and by the canvas at once) is not worth a fault here.
fn draw(json: &[u8], w: u32, h: u32, count: u32) -> Result<Vec<Vec<u8>>> {
    let size = u32::try_from(json.len()).context("the animation is too large")?;
    let mut buffer = vec![0u32; w as usize * h as usize];
    let mut frames = Vec::with_capacity(count as usize);
    // SAFETY: the canvas draws into `buffer`, which is w x h words, is
    // not moved and outlives every call below; the JSON is copied by ThorVG (copy:
    // true) before load returns; every pointer handed back is checked
    // before it is used.
    unsafe {
        held(tvg_engine_init(0), "the renderer did not start")?;
        let canvas = tvg_swcanvas_create(ENGINE_DEFAULT);
        let animation = tvg_animation_new();
        if canvas.is_null() || animation.is_null() {
            bail!("the renderer did not start");
        }
        // The one pointer to the pixels: ThorVG writes through it and the
        // frames are read through it, so no reference to `buffer` is made
        // while ThorVG holds it.
        let pixels = buffer.as_mut_ptr();
        held(tvg_swcanvas_set_target(canvas, pixels, w, w, h, ABGR8888S), "the renderer refused the canvas")?;
        let picture = tvg_animation_get_picture(animation);
        if picture.is_null() {
            bail!("the renderer did not start");
        }
        if tvg_picture_load_data(picture, json.as_ptr().cast(), size, c"lottie+json".as_ptr(), std::ptr::null(), true) != 0 {
            bail!("the renderer cannot read this animation");
        }
        held(tvg_picture_set_size(picture, w as c_float, h as c_float), "the renderer refused the size")?;
        held(tvg_canvas_add(canvas, picture), "the renderer refused the animation")?;
        let mut total: c_float = 0.0;
        held(tvg_animation_get_total_frame(animation, &mut total), "the animation has no frames")?;
        if !total.is_finite() || total < 1.0 {
            bail!("the animation has no frames");
        }
        for i in 0..count {
            // Asking for the frame already shown is answered with
            // "nothing to do", which is not a failure.
            let _ = tvg_animation_set_frame(animation, i as c_float * total / count as c_float);
            held(tvg_canvas_update(canvas), "drawing a frame")?;
            held(tvg_canvas_draw(canvas, true), "drawing a frame")?;
            held(tvg_canvas_sync(canvas), "drawing a frame")?;
            let drawn = std::slice::from_raw_parts(pixels, w as usize * h as usize);
            frames.push(drawn.iter().flat_map(|p| p.to_le_bytes()).collect());
        }
    }
    Ok(frames)
}

#[cfg(test)]
mod tests {
    use super::*;

    const SPEC: Spec = Spec { max_side: 256, fps: 30, max_frames: 90, max_seconds: 6.0, max_bytes: 512 << 10, quality: 75 };

    /// A square that slides across a 512 canvas for one second.
    fn sample(frames: u32) -> String {
        format!(
            r#"{{"v":"5.5.2","fr":30,"ip":0,"op":{frames},"w":512,"h":512,"nm":"t","ddd":0,"assets":[],"layers":[{{"ddd":0,"ind":1,"ty":4,"nm":"s","sr":1,
            "ks":{{"o":{{"a":0,"k":100}},"r":{{"a":0,"k":0}},"p":{{"a":1,"k":[{{"t":0,"s":[100,256,0],"i":{{"x":[0.5],"y":[1]}},"o":{{"x":[0.5],"y":[0]}}}},{{"t":{frames},"s":[400,256,0]}}]}},"a":{{"a":0,"k":[0,0,0]}},"s":{{"a":0,"k":[100,100,100]}}}},
            "ao":0,"shapes":[{{"ty":"gr","it":[{{"ty":"rc","d":1,"s":{{"a":0,"k":[120,120]}},"p":{{"a":0,"k":[0,0]}},"r":{{"a":0,"k":12}}}},{{"ty":"fl","c":{{"a":0,"k":[0.1,0.5,0.9,1]}},"o":{{"a":0,"k":100}},"r":1}},
            {{"ty":"tr","p":{{"a":0,"k":[0,0]}},"a":{{"a":0,"k":[0,0]}},"s":{{"a":0,"k":[100,100]}},"r":{{"a":0,"k":0}},"o":{{"a":0,"k":100}}}}]}}],"ip":0,"op":{frames},"st":0,"bm":0}}]}}"#
        )
    }

    #[test]
    fn an_animation_becomes_an_animated_webp() {
        let a = convert(sample(30).as_bytes(), &SPEC).unwrap();
        assert_eq!((a.w, a.h, a.frames), (256, 256, 30));
        assert_eq!(&a.bytes[..4], b"RIFF");
        assert!(a.bytes.windows(4).any(|c| c == b"ANIM"), "the WebP is animated");
        assert!(a.bytes.len() as u64 <= SPEC.max_bytes);
    }

    #[test]
    fn frames_are_capped_not_the_length() {
        let a = convert(sample(150).as_bytes(), &SPEC).unwrap();
        assert_eq!(a.frames, 90);
    }

    /// `sample` with a dashed outline of `n` dash lengths.
    fn dashed(n: usize) -> String {
        let dash = vec![r#"{"n":"d","v":{"a":0,"k":1}}"#; n].join(",");
        let stroke = format!(r#"{{"ty":"st","c":{{"a":0,"k":[1,0,0,1]}},"o":{{"a":0,"k":100}},"w":{{"a":0,"k":2}},"d":[{dash}]}},{{"ty":"fl""#);
        sample(2).replacen(r#"{"ty":"fl""#, &stroke, 1)
    }

    // ThorVG counted the dashes of an outline in eight bits, and the 255th
    // was written past the end of its list (GHSA-mm64-4gxf-p8vp; native.sh
    // corrects it). 70,000 is more than sixteen bits count.
    #[test]
    fn an_outline_of_many_dashes_is_drawn() {
        for n in [3, 300, 70_000] {
            assert_eq!(convert(dashed(n).as_bytes(), &SPEC).unwrap().frames, 2, "{n} dashes");
        }
    }

    #[test]
    fn bounds_refuse() {
        let Err(too_long) = convert(sample(30 * 60).as_bytes(), &SPEC) else {
            panic!("a minute of animation passed the six-second limit");
        };
        assert!(format!("{too_long:#}").contains("at most 6 s"), "{too_long:#}");
        assert!(convert(b"{}", &SPEC).is_err());
        assert!(convert(b"not json", &SPEC).is_err());
        let huge = sample(30).replace(r#""w":512,"h":512"#, r#""w":90000,"h":90000"#);
        assert!(convert(huge.as_bytes(), &SPEC).is_err());
        let deep = format!("{}1{}", "[".repeat(100_000), "]".repeat(100_000));
        assert!(convert(deep.as_bytes(), &SPEC).is_err());
        let tiny = Spec { max_bytes: 200, ..SPEC };
        assert!(convert(sample(30).as_bytes(), &tiny).is_err());
    }
}
