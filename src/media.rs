use super::*;
use files::Tree;
use image::{ImageDecoder, ImageFormat, ImageReader};
use std::io::{BufReader, Cursor, Read};

const TOO_LARGE: Error = Error(Code::PAYLOAD_TOO_LARGE);

pub fn preview(rt: &runtime::Runtime, r: &Request, tree: &Tree, path: &str) -> Result<Response> {
    if !tree.user.perm.download {
        return Err(Error(Code::ACCEPTED));
    }
    let (size, target) = path[1..].split_once('/').ok_or(BAD)?;
    let edge = match size {
        "thumb" => 256,
        "big" => 1080,
        _ => return Err(BAD),
    };
    let file = tree.path(target)?;
    let source = File::open(&file)?;
    let meta = source.metadata()?;
    if meta.len() > 50 << 20 {
        return Err(TOO_LARGE);
    }
    let format = ImageFormat::from_path(&file).ok();
    let mime = mime_guess::from_path(&file).first_or_octet_stream();
    if mime.type_() != "image" && tree.info(target)?["type"] != "image" {
        return Err(Error(Code::NOT_IMPLEMENTED));
    }
    if (size == "thumb" && !rt.thumbs) || (size == "big" && !rt.resize) {
        return tree.download(r, target);
    }
    let Some(
        original @ (ImageFormat::Png | ImageFormat::Jpeg | ImageFormat::Tiff | ImageFormat::Bmp),
    ) = format
    else {
        return tree.download(r, target);
    };
    let output_format = if size == "thumb" {
        ImageFormat::Jpeg
    } else {
        original
    };
    let key = validator(&file, &meta, &format!("preview-v2-{size}"));
    let etag = format!("\"{key}\"");
    files::precondition(r, &etag, &meta)?;
    if r.not_modified(&etag) {
        return Ok((Code::NOT_MODIFIED, [("etag", etag)]).into_response());
    }
    if let Some(hit) = rt.cache.as_ref().and_then(|c| c.read(&key)) {
        return files::media_response(r, &file, &etag, output_format.to_mime_type(), hit);
    }
    let Ok(_slot) = rt.processors.try_acquire() else {
        return Ok((Code::SERVICE_UNAVAILABLE, [("retry-after", "1")]).into_response());
    };

    let mut reader = ImageReader::new(BufReader::new(source)).with_guessed_format()?;
    let mut limits = image::Limits::default();
    limits.max_image_width = Some(10000);
    limits.max_image_height = Some(10000);
    limits.max_alloc = Some(160 << 20);
    reader.limits(limits);
    let mut decoder = reader
        .into_decoder()
        .map_err(|_| Error(Code::UNSUPPORTED_MEDIA_TYPE))?;
    let (w, h) = decoder.dimensions();
    if u64::from(w) * u64::from(h) > 36_000_000 || decoder.total_bytes() > 160 << 20 {
        return Err(TOO_LARGE);
    }
    let orientation = decoder.orientation().ok();
    let mut img = image::DynamicImage::from_decoder(decoder).map_err(|_| BAD)?;
    if let Some(o) = orientation {
        img.apply_orientation(o);
    }
    if size == "thumb" {
        let (w, h) = (img.width(), img.height());
        let side = w.min(h);
        let cropped = img.crop_imm((w - side) / 2, (h - side) / 2, side, side);
        img = cropped.resize_exact(edge, edge, image::imageops::FilterType::Nearest);
    } else if w > edge || h > edge {
        img = img.thumbnail(edge, edge);
    }
    let mut output = Cursor::new(Vec::new());
    img.write_to(&mut output, output_format)
        .map_err(|_| SERVER)?;
    let bytes = output.into_inner();
    if let Some(cache) = &rt.cache {
        let _ = cache.store(&key, &bytes);
    }
    files::media_response(r, &file, &etag, output_format.to_mime_type(), bytes)
}

fn subtitle_dir(path: &str) -> bool {
    let name = path.rsplit('/').next().unwrap_or_default();
    name.eq_ignore_ascii_case("subs") || name.eq_ignore_ascii_case("subtitles")
}

pub fn subtitle_candidate(path: &str) -> bool {
    supported(path) || subtitle_dir(path)
}

pub fn subtitles(tree: &Tree, path: &str, siblings: Option<&[String]>) -> Result<Vec<String>> {
    let (dir, file) = path.rsplit_once('/').ok_or(BAD)?;
    let stem = file.rsplit_once('.').map_or(file, |(s, _)| s);
    let entries;
    let candidates = if let Some(names) = siblings {
        names
    } else {
        entries = tree.walk(&clean(dir).map_err(|_| BAD)?, false, false)?;
        &entries
    };
    let matches = |p: &str| p.rsplit('/').next().is_some_and(|n| n.starts_with(stem));
    let is_subtitle = |p: &str| supported(p) && tree.path(p).is_ok_and(|f| f.is_file());
    let mut items = Vec::new();
    for entry in candidates {
        if matches(entry) && is_subtitle(entry) {
            items.push(entry.clone());
        } else if subtitle_dir(entry) && tree.path(entry)?.is_dir() {
            for sub in tree.walk(entry, false, false)? {
                if is_subtitle(&sub) {
                    items.push(sub);
                } else if matches(&sub) && tree.path(&sub)?.is_dir() {
                    items.extend(
                        tree.walk(&sub, false, false)?
                            .into_iter()
                            .filter(|p| is_subtitle(p)),
                    );
                }
            }
        }
    }
    items.sort_by(|a, b| Path::new(a).components().cmp(Path::new(b).components()));
    Ok(items)
}

fn supported(path: &str) -> bool {
    path.rsplit_once('.').is_some_and(|(_, ext)| {
        matches!(
            ext.to_ascii_lowercase().as_str(),
            "vtt" | "srt" | "ass" | "ssa"
        )
    })
}

pub fn subtitle(r: &Request, tree: &Tree, path: &str) -> Result<Response> {
    if !tree.user.perm.download {
        return Err(Error(Code::ACCEPTED));
    }
    let file = tree.path(path)?;
    let meta = file.metadata()?;
    if meta.is_dir() || !supported(path) {
        return Err(BAD);
    }
    let mut data = Vec::new();
    if meta.len() > 4 << 20 {
        return Err(TOO_LARGE);
    }
    let source = File::open(&file)?;
    let tag = format!("\"{}\"", validator(&file, &source.metadata()?, "subtitle"));
    files::precondition(r, &tag, &meta)?;
    if r.not_modified(&tag) {
        return Ok((Code::NOT_MODIFIED, [("etag", tag)]).into_response());
    }
    static SLOTS: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(2);
    let ext = path.to_ascii_lowercase();
    let _permit = if ext.ends_with(".vtt") {
        None
    } else {
        let Ok(slot) = SLOTS.try_acquire() else {
            return Ok((Code::SERVICE_UNAVAILABLE, [("retry-after", "1")]).into_response());
        };
        Some(slot)
    };
    source.take((4 << 20) + 1).read_to_end(&mut data)?;
    if data.len() > 4 << 20 {
        return Err(TOO_LARGE);
    }
    if !ext.ends_with(".vtt") {
        data = subtitles::convert(&data, ext.ends_with(".srt"))?;
    }
    files::media_response(r, &file, &tag, "text/vtt", data)
}

use sha2::{Digest, Sha256};
use std::time::{Duration, SystemTime};

pub struct Cache {
    directory: PathBuf,
    capacity: u64,
    age: Duration,
    lock: std::sync::Mutex<()>,
}

impl Cache {
    pub fn new(directory: PathBuf, mb: u64, age: Duration) -> anyhow::Result<Self> {
        ensure!(mb > 0, "cache size must be positive");
        let cache = Self {
            directory,
            capacity: mb.checked_mul(1 << 20).context("cache too large")?,
            age,
            lock: Default::default(),
        };
        cache.trim()?;
        Ok(cache)
    }
    fn trim(&self) -> io::Result<()> {
        let mut files = vec![];
        let mut used = 0;
        for e in fs::read_dir(&self.directory)? {
            let e = e?;
            let name = e.file_name();
            let Some(key) = name.to_str().and_then(|v| v.strip_prefix("hy-preview-")) else {
                continue;
            };
            if key.len() != 64
                || !key.bytes().all(|b| b.is_ascii_hexdigit())
                || !e.file_type()?.is_file()
            {
                continue;
            }
            let meta = e.metadata()?;
            let modified = meta.modified()?;
            if modified.elapsed().unwrap_or_default() > self.age {
                fs::remove_file(e.path())?;
                continue;
            }
            used += meta.len();
            files.push((modified, e.path(), meta.len()));
        }
        files.sort_unstable();
        for (_, path, len) in files {
            if used <= self.capacity {
                break;
            }
            fs::remove_file(path)?;
            used -= len;
        }
        Ok(())
    }
    fn read(&self, key: &str) -> Option<Vec<u8>> {
        let p = self.directory.join(format!("hy-preview-{key}"));
        let meta = p.symlink_metadata().ok()?;
        if !meta.is_file()
            || meta.modified().ok()?.elapsed().ok()? > self.age
            || meta.len() > self.capacity
        {
            return None;
        }
        fs::read(p).ok()
    }
    fn store(&self, key: &str, bytes: &[u8]) -> io::Result<()> {
        use std::io::Write;
        if bytes.len() as u64 > self.capacity {
            return Ok(());
        }
        let _guard = self
            .lock
            .lock()
            .map_err(|_| io::Error::other("cache unavailable"))?;
        let mut tmp = tempfile::NamedTempFile::new_in(&self.directory)?;
        tmp.write_all(bytes)?;
        tmp.persist(self.directory.join(format!("hy-preview-{key}")))?;
        self.trim()
    }
}
pub fn validator(path: &Path, meta: &fs::Metadata, variant: &str) -> String {
    #[cfg(unix)]
    let (device, id) = {
        use std::os::unix::fs::MetadataExt;
        (meta.dev(), meta.ino())
    };
    #[cfg(windows)]
    let (device, id) = {
        use std::os::windows::fs::MetadataExt;
        (0, meta.creation_time())
    };
    let time = meta
        .modified()
        .unwrap_or(SystemTime::UNIX_EPOCH)
        .duration_since(SystemTime::UNIX_EPOCH)
        .unwrap_or_default()
        .as_nanos();
    format!(
        "{:x}",
        Sha256::digest(format!(
            "{}:{}:{}:{}:{}:{}",
            variant,
            path.display(),
            device,
            id,
            time,
            meta.len()
        ))
    )
}
