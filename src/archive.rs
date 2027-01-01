use super::*;
use files::Tree;
use std::io::Write;

fn tar<W: Write>(writer: W, entries: &[(String, PathBuf)]) -> Result<W> {
    let mut archive = tar::Builder::new(writer);
    archive.follow_symlinks(false);
    for (name, path) in entries {
        archive.append_path_with_name(path, name)?;
    }
    Ok(archive.into_inner()?)
}

pub fn download(tree: &Tree, r: &Request, path: &str) -> Result<Response> {
    let selected = r
        .param("files")
        .split(',')
        .map(|s| clean(&format!("{path}/{}", decode(s)?)).map_err(|_| BAD))
        .collect::<Result<Vec<_>>>()?;
    let common = Path::new(&selected[0])
        .ancestors()
        .find(|c| selected.iter().all(|p| Path::new(p).starts_with(c)))
        .ok_or(BAD)?;
    let base = common
        .file_name()
        .or_else(|| tree.root.file_name())
        .and_then(|s| s.to_str())
        .unwrap_or("download");
    let prefix = if selected.len() > 1 { "_" } else { "" };
    let mut entries = Vec::new();
    let mut seen = std::collections::HashSet::new();
    for start in &selected {
        let root = match tree.path(start) {
            Ok(p) if p.exists() => p,
            Ok(_) | Err(Error(Code::NOT_FOUND | Code::FORBIDDEN)) => continue,
            Err(e) => return Err(e),
        };
        let mut paths = vec![start.clone()];
        if root.is_dir() {
            paths.extend(tree.walk(start, true, false)?);
        }
        for path in paths {
            let name = Path::new(&path)
                .strip_prefix(common)
                .map_err(|_| BAD)?
                .to_str()
                .ok_or(BAD)?;
            if name.is_empty() || !seen.insert(name.to_owned()) {
                continue;
            }
            if name.contains(':') {
                return Err(BAD);
            }
            // Tar must archive the already checked file contents, never a host link target.
            entries.push((name.to_owned(), tree.path(&path)?.canonicalize()?));
        }
    }
    let mut file = tempfile::tempfile()?;
    let ext = match r.param("algo") {
        "" | "zip" | "true" => {
            let mut archive = zip::ZipWriter::new(&mut file);
            let options = zip::write::SimpleFileOptions::default().large_file(true);
            for (name, p) in entries {
                if p.is_dir() {
                    archive.add_directory(name, options).map_err(|_| SERVER)?;
                } else {
                    archive.start_file(name, options).map_err(|_| SERVER)?;
                    io::copy(&mut File::open(p)?, &mut archive)?;
                }
            }
            archive.finish().map_err(|_| SERVER)?;
            "zip"
        }
        "tar" => {
            tar(&mut file, &entries)?;
            "tar"
        }
        "targz" => {
            tar(
                flate2::write::GzEncoder::new(&mut file, Default::default()),
                &entries,
            )?
            .finish()?;
            "tar.gz"
        }
        "tarbz2" => {
            tar(
                bzip2::write::BzEncoder::new(&mut file, Default::default()),
                &entries,
            )?
            .finish()?;
            "tar.bz2"
        }
        "tarxz" => {
            tar(
                lzma_rust2::XzWriter::new(&mut file, lzma_rust2::XzOptions::with_preset(3))?,
                &entries,
            )?
            .finish()?;
            "tar.xz"
        }
        "tarlz4" => {
            tar(lz4_flex::frame::FrameEncoder::new(&mut file), &entries)?
                .finish()
                .map_err(|_| SERVER)?;
            "tar.lz4"
        }
        "tarsz" => {
            tar(snap::write::FrameEncoder::new(&mut file), &entries)?
                .into_inner()
                .map_err(|_| SERVER)?;
            "tar.sz"
        }
        "tarbr" => {
            tar(
                brotli::CompressorWriter::new(&mut file, 65536, 4, 22),
                &entries,
            )?
            .into_inner();
            "tar.br"
        }
        "tarzst" => {
            tar(zstd::Encoder::new(&mut file, 3)?, &entries)?.finish()?;
            "tar.zst"
        }
        _ => return Err(SERVER),
    };
    files::stream(r, file, &format!("{prefix}{base}.{ext}"), false)
}
