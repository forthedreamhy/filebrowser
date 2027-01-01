use super::*;
pub fn resolve(root: &Path, path: &str) -> Result<PathBuf> {
    let mut dest = root.to_owned();
    for part in clean(path)
        .map_err(|_| BAD)?
        .split('/')
        .filter(|c| !c.is_empty())
    {
        dest.push(part);
        match dest.symlink_metadata() {
            Ok(meta) => require(meta.is_file() || meta.is_dir())?,
            Err(e) if e.kind() == io::ErrorKind::NotFound => (),
            Err(e) => return Err(e.into()),
        }
    }
    Ok(dest)
}

use axum::body::Body;
use std::io::{Read, Seek, SeekFrom, Write};
use store::Rule;
use tokio::io::AsyncReadExt;

pub struct Tree<'a> {
    sniff: bool,
    external_links: bool,
    reserved: Arc<Vec<PathBuf>>,
    pub root: PathBuf,
    pub user: &'a User,
    pub rules: Vec<Rule>,
    pub base: String,
}

// Go decodes each invalid byte as one replacement character. A 512-byte
// probe can truncate a multibyte character, so tolerate a short trailing run.
fn text_header(bytes: &[u8]) -> bool {
    let mut trailing = 0;
    for ch in go_text(bytes).chars() {
        if ch == '\u{fffd}' {
            trailing += 1;
        } else if ch <= '\u{8}' || trailing > 0 {
            return false;
        }
    }
    trailing <= 4
}
fn go_text(bytes: &[u8]) -> String {
    let mut text = String::with_capacity(bytes.len());
    for chunk in bytes.utf8_chunks() {
        text.push_str(chunk.valid());
        text.extend(chunk.invalid().iter().map(|_| '\u{fffd}'));
    }
    text
}

fn natural_cmp(left: &str, right: &str) -> std::cmp::Ordering {
    let (mut a, mut b) = (left.as_bytes(), right.as_bytes());
    while let (Some(x), Some(y)) = (a.first(), b.first()) {
        if x.is_ascii_digit() && y.is_ascii_digit() {
            let n = a.iter().take_while(|c| c.is_ascii_digit()).count();
            let m = b.iter().take_while(|c| c.is_ascii_digit()).count();
            let digits = |v: &u8| *v != b'0';
            let (l, r) = (
                &a[a[..n].iter().position(digits).unwrap_or(n)..n],
                &b[b[..m].iter().position(digits).unwrap_or(m)..m],
            );
            let cmp = l.len().cmp(&r.len()).then(l.cmp(r)).then(n.cmp(&m));
            if !cmp.is_eq() {
                return cmp;
            }
            a = &a[n..];
            b = &b[m..];
        } else {
            if x != y {
                return x.cmp(y);
            }
            a = &a[1..];
            b = &b[1..];
        }
    }
    a.len().cmp(&b.len())
}

fn join(dir: &str, name: &str) -> String {
    format!(
        "{}/{}",
        dir.trim_end_matches('/'),
        name.trim_start_matches('/')
    )
}

#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
struct Entry {
    name: String,
    path: String,
    size: u64,
    modified: String,
    is_dir: bool,
}
#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
struct FileInfo {
    #[serde(flatten)]
    entry: Entry,
    #[serde(rename = "type")]
    kind: &'static str,
    mode: u32,
    extension: String,
    is_symlink: bool,
    #[serde(skip_serializing_if = "Vec::is_empty")]
    subtitles: Vec<String>,
}
#[derive(serde::Serialize)]
#[serde(rename_all = "camelCase")]
struct Directory {
    #[serde(flatten)]
    info: Value,
    sorting: Value,
    num_dirs: usize,
    num_files: usize,
    items: Vec<FileInfo>,
}

impl Entry {
    fn new(path: String, name: String, meta: &fs::Metadata) -> Result<Self> {
        let modified: chrono::DateTime<chrono::Utc> = meta.modified()?.into();
        Ok(Self {
            name,
            path,
            size: meta.len(),
            modified: modified.to_rfc3339(),
            is_dir: meta.is_dir(),
        })
    }
}

struct SearchFilter {
    case_sensitive: bool,
    types: Vec<String>,
    terms: Vec<String>,
}
impl SearchFilter {
    fn parse(query: &str) -> Self {
        static TYPE: std::sync::LazyLock<regex::Regex> =
            std::sync::LazyLock::new(|| regex::Regex::new(r"type:([A-Za-z0-9_]+)").unwrap());
        let case_sensitive = query.contains("case:sensitive");
        let text = query
            .replace("case:sensitive", "")
            .replace("case:insensitive", "");
        let types = TYPE
            .captures_iter(&text)
            .map(|c| c[1].to_string())
            .collect();
        let phrase = TYPE.replace_all(&text, "");
        let phrase = if case_sensitive {
            phrase.trim().to_owned()
        } else {
            phrase.trim().to_lowercase()
        };
        let terms = if let Some(s) = phrase.strip_prefix('"').and_then(|s| s.strip_suffix('"')) {
            vec![s.to_owned()]
        } else {
            phrase.split_whitespace().map(str::to_owned).collect()
        };
        Self {
            case_sensitive,
            types,
            terms,
        }
    }
    fn matches(&self, name: &str) -> bool {
        let mime = mime_guess::from_path(name);
        if !self.types.is_empty()
            && !self.types.iter().any(|kind| match kind.as_str() {
                "audio" | "music" => mime.first().is_some_and(|m| m.type_() == "audio"),
                "video" | "image" => mime.first().is_some_and(|m| m.type_() == kind.as_str()),
                ext => name.rsplit_once('.').is_some_and(|(_, s)| s == ext),
            })
        {
            return false;
        }
        if self.terms.is_empty() {
            return true;
        }
        let folded;
        let text = if self.case_sensitive {
            name
        } else {
            folded = name.to_lowercase();
            &folded
        };
        self.terms.iter().any(|t| text.contains(t))
    }
}

impl<'a> Tree<'a> {
    pub fn new(app: &App, user: &'a User, base: &str) -> Result<Self> {
        let mut rules = Rule::compile(&app.db.settings["rules"]).map_err(|_| DENIED)?;
        rules.extend(Rule::compile(&user.rules).map_err(|_| DENIED)?);
        let root = resolve(&app.root, &user.scope)?;
        let mut tree = Self {
            sniff: app.runtime.sniff,
            external_links: app.runtime.external_links && app.db.settings["teamIsolation"] != true,
            reserved: app.runtime.reserved.clone(),
            root,
            user,
            rules,
            base: "/".into(),
        };
        if base != "/" {
            tree.root = tree.path(base)?.canonicalize()?;
        }
        tree.base = base.to_owned();
        Ok(tree)
    }

    // Keep the logical path so rename/unlink operate on the link itself.
    // For a new child, validate the nearest existing ancestor. Never create
    // through a dangling link or follow a special file.
    pub fn path(&self, path: &str) -> Result<PathBuf> {
        self.check(path)?;
        let logical = if path == "/" {
            self.root.clone()
        } else {
            self.root.join(path.trim_start_matches('/'))
        };
        let mut existing = logical.as_path();
        loop {
            match existing.symlink_metadata() {
                Ok(_) => break,
                Err(e) if e.kind() == io::ErrorKind::NotFound && existing != self.root => {
                    existing = existing.parent().ok_or(DENIED)?;
                }
                Err(e) => return Err(e.into()),
            }
        }
        let real = existing.canonicalize()?;
        let metadata = real.metadata()?;
        require(metadata.is_file() || metadata.is_dir())?;
        let target = real.join(logical.strip_prefix(existing).map_err(|_| DENIED)?);
        self.check_target(&target)?;
        Ok(logical)
    }

    fn check_target(&self, target: &Path) -> Result<()> {
        require(!self.reserved.iter().any(|p| target.starts_with(p)))?;
        if let Ok(relative) = target.strip_prefix(&self.root) {
            let relative = relative.to_str().ok_or(BAD)?;
            #[cfg(windows)]
            let relative = &relative.replace('\\', "/");
            self.check(relative)
        } else {
            require(self.external_links)
        }
    }

    // For a plain entry under an already validated, canonical parent the
    // directory entry itself supplies the metadata. All links and aliases
    // still require the full scope and target checks.
    fn entry_meta(
        &self,
        entry: &fs::DirEntry,
        path: &str,
        plain_parent: bool,
    ) -> Result<fs::Metadata> {
        let meta = entry.metadata()?;
        if plain_parent && !meta.is_symlink() {
            require(meta.is_file() || meta.is_dir())?;
            self.check(path)?;
            let file = entry.path();
            require(!self.reserved.iter().any(|p| file.starts_with(p)))?;
        } else {
            self.path(path)?;
        }
        Ok(meta)
    }

    fn broken_link(&self, entry: &fs::DirEntry, path: &str) -> Option<FileInfo> {
        #[cfg(unix)]
        use std::os::unix::fs::PermissionsExt;
        let link = entry.path();
        let meta = link.symlink_metadata().ok()?;
        if !meta.is_symlink() {
            return None;
        }
        self.check(path).ok()?;
        let target = link.parent()?.join(link.read_link().ok()?);
        let parent = target.parent()?.canonicalize().ok()?;
        self.check_target(&parent.join(target.file_name()?)).ok()?;
        Some(FileInfo {
            entry: Entry::new(path.into(), entry.file_name().into_string().ok()?, &meta).ok()?,
            kind: "invalid_link",
            #[cfg(not(unix))]
            mode: 1 << 27,
            #[cfg(unix)]
            mode: (meta.permissions().mode() & 0o777) | (1 << 27),
            is_symlink: true,
            extension: link
                .extension()
                .and_then(|e| e.to_str())
                .map(|e| format!(".{e}"))
                .unwrap_or_default(),
            subtitles: vec![],
        })
    }

    fn listing(&self, r: &Request, path: &str, dir: &Path) -> Result<Vec<FileInfo>> {
        let mut items = Vec::new();
        let plain = dir.canonicalize()? == dir;
        for entry in fs::read_dir(dir)? {
            r.check_connection()?;
            let entry = entry?;
            let Ok(name) = entry.file_name().into_string() else {
                continue;
            };
            let child = join(path, &name);
            let info = self
                .entry_meta(&entry, &child, plain)
                .and_then(|meta| self.describe(&child, entry.path(), meta, true));
            match info {
                Ok(info) => items.push(info),
                Err(Error(Code::NOT_FOUND)) => {
                    if let Some(link) = self.broken_link(&entry, &child) {
                        items.push(link);
                    }
                }
                Err(Error(Code::FORBIDDEN | Code::BAD_REQUEST)) => continue,
                Err(err) => return Err(err),
            }
        }
        if self.user.perm.download && items.iter().any(|i| i.kind == "video") {
            let candidates = items
                .iter()
                .filter(|i| i.kind != "invalid_link" && media::subtitle_candidate(&i.entry.path))
                .map(|i| i.entry.path.clone())
                .collect::<Vec<_>>();
            for item in items.iter_mut().filter(|i| i.kind == "video") {
                r.check_connection()?;
                item.subtitles = media::subtitles(self, &item.entry.path, Some(&candidates))?;
            }
        }
        Ok(items)
    }

    fn check(&self, path: &str) -> Result<()> {
        let path = clean(path).map_err(|_| BAD)?;
        let relative = if self.base == "/" {
            path
        } else {
            clean(&join(&self.base, &path)).map_err(|_| BAD)?
        };
        require(!self.user.hide_dotfiles || !relative.split('/').any(|s| s.starts_with('.')))?;
        require(
            self.rules
                .iter()
                .rev()
                .find_map(|r| r.check(&relative))
                .unwrap_or(true),
        )?;
        Ok(())
    }

    // Mutations must validate the entire subtree before changing anything.
    // Listings and downloads omit inaccessible entries.
    pub fn walk(&self, start: &str, recursive: bool, strict: bool) -> Result<Vec<String>> {
        let mut queue = vec![start.to_owned()];
        let mut paths = Vec::new();
        while let Some(parent) = queue.pop() {
            for entry in fs::read_dir(self.path(&parent)?)? {
                let entry = entry?;
                let Ok(name) = entry.file_name().into_string() else {
                    if strict {
                        return Err(DENIED);
                    }
                    continue;
                };
                let child = join(&parent, &name);
                if let Err(err) = self.path(&child) {
                    if strict {
                        return Err(err);
                    }
                    continue;
                }
                if recursive && entry.file_type()?.is_dir() {
                    queue.push(child.clone())
                }
                paths.push(child);
            }
        }
        Ok(paths)
    }

    pub fn info(&self, path: &str) -> Result<Value> {
        let file = self.path(path)?;
        let meta = file.symlink_metadata()?;
        serde_json::to_value(self.describe(path, file, meta, false)?).map_err(|_| SERVER)
    }

    fn describe(
        &self,
        path: &str,
        file: PathBuf,
        link_meta: fs::Metadata,
        listing: bool,
    ) -> Result<FileInfo> {
        let is_symlink = link_meta.is_symlink();
        let target;
        let meta = if is_symlink {
            target = file.metadata()?;
            &target
        } else {
            &link_meta
        };
        let ext = file
            .file_name()
            .and_then(|name| name.to_str())
            .and_then(|name| name.rfind('.').map(|i| &name[i..]))
            .unwrap_or_default();
        let guessed = mime_guess::from_path(&file).first_or_octet_stream();
        let mut buffer = [0u8; 512];
        let len = if (!listing || self.sniff)
            && meta.is_file()
            && !matches!(guessed.type_().as_str(), "audio" | "video" | "image")
        {
            File::open(&file)
                .and_then(|mut f| f.read(&mut buffer))
                .unwrap_or_default()
        } else {
            0
        };
        let header = &buffer[..len];
        let detected = if guessed.essence_str() == "application/octet-stream" {
            infer::get(header)
        } else {
            None
        };
        let mime = detected
            .and_then(|v| v.mime_type().parse().ok())
            .unwrap_or(guessed);
        let kind = if meta.is_dir() {
            ""
        } else {
            match mime.type_().as_str() {
                "image" => "image",
                "audio" => "audio",
                "video" => "video",
                _ if mime.essence_str() == "application/pdf" => "pdf",
                _ if meta.len() <= 10 << 20 && (mime.type_() == "text" || text_header(header)) => {
                    if listing || self.user.perm.modify {
                        "text"
                    } else {
                        "textImmutable"
                    }
                }
                _ => "blob",
            }
        };
        #[cfg(unix)]
        let mode = {
            use std::os::unix::fs::PermissionsExt;
            let bits = meta.permissions().mode() & 0o777;
            if !listing && is_symlink {
                (link_meta.permissions().mode() & 0o777) | 1 << 27
            } else if meta.is_dir() {
                bits | 1 << 31
            } else {
                bits
            }
        };
        #[cfg(not(unix))]
        let mode = 0;
        let name = if path == "/" && self.base == "/" {
            ""
        } else {
            file.file_name().and_then(|n| n.to_str()).unwrap_or("")
        };
        let subtitles = if !listing && kind == "video" && path != "/" && self.user.perm.download {
            media::subtitles(self, path, None)?
        } else {
            vec![]
        };
        Ok(FileInfo {
            entry: Entry::new(path.into(), name.into(), meta)?,
            kind,
            is_symlink,
            mode,
            extension: ext.into(),
            subtitles,
        })
    }

    fn recursive(&self, r: &Request, dir: &str) -> Result<Response> {
        let root = self.path(dir)?;
        if !root.metadata()?.is_dir() {
            return Err(BAD);
        }
        let mut pending = vec![(dir.to_owned(), root)];
        let mut entries = Vec::new();
        while let Some((parent, folder)) = pending.pop() {
            r.check_connection()?;
            let plain = folder.canonicalize()? == folder;
            let children = match fs::read_dir(&folder) {
                Ok(children) => children,
                Err(_) if parent != dir => continue,
                Err(e) => return Err(e.into()),
            };
            for child in children.flatten() {
                r.check_connection()?;
                let Ok(name) = child.file_name().into_string() else {
                    continue;
                };
                let path = join(&parent, &name);
                let Ok(meta) = self.entry_meta(&child, &path, plain) else {
                    continue;
                };
                if meta.is_dir() {
                    pending.push((path.clone(), child.path()));
                }
                entries.push(Entry::new(path, name, &meta)?);
            }
        }
        // Match afero.Walk's sorted, depth-first traversal.
        entries.sort_unstable_by(|a, b| {
            Path::new(&a.path)
                .components()
                .cmp(Path::new(&b.path).components())
        });
        r.check_connection()?;
        json_response(entries)
    }

    pub fn resource(&self, r: &Request, path: &str, token: Option<&str>) -> Result<Response> {
        let mut data = self.info(path)?;
        let csv = r.header("x-encoding") == "true"
            && r.header("x-preview") == "csv"
            && path.to_ascii_lowercase().ends_with(".csv");
        if token.is_none() && path != "/" && r.route.ends_with('/') {
            data["path"] = json!(format!("{path}/"));
        }
        if token.is_some() && data["isDir"] == true {
            data["name"] = json!(self.base.rsplit('/').next().unwrap_or_default());
        }
        let file = self.path(path)?;
        if let Some(t) = token.filter(|t| !t.is_empty()) {
            data["token"] = json!(t);
        }
        if file.is_dir() {
            let mut items = self.listing(r, path, &file)?;
            let sorting = if token.is_some() {
                json!({"by":"name","asc":false})
            } else {
                self.user
                    .profile
                    .get("sorting")
                    .filter(|s| s["by"].as_str().is_some_and(|s| !s.is_empty()))
                    .cloned()
                    .unwrap_or(json!({"by":"name","asc":true}))
            };
            let by = sorting["by"].as_str().unwrap_or("name");
            let asc = sorting["asc"] != false;
            // Go starts with alphabetically ordered directory entries.
            items.sort_unstable_by(|a, b| a.entry.name.cmp(&b.entry.name));
            match by {
                "size" | "modified" => items.sort_by(|a, b| {
                    let (a, b) = (&a.entry, &b.entry);
                    let order = if by == "size" {
                        b.is_dir.cmp(&a.is_dir).then(a.size.cmp(&b.size))
                    } else {
                        a.modified.cmp(&b.modified)
                    };
                    if asc { order } else { order.reverse() }
                }),
                _ => {
                    let mut keyed = items
                        .into_iter()
                        .map(|i| (i.entry.name.to_lowercase(), i))
                        .collect::<Vec<_>>();
                    keyed.sort_by(|(a, x), (b, y)| {
                        y.entry.is_dir.cmp(&x.entry.is_dir).then_with(|| {
                            if asc {
                                natural_cmp(b, a)
                            } else {
                                natural_cmp(a, b)
                            }
                        })
                    });
                    items = keyed.into_iter().map(|(_, i)| i).collect();
                }
            }
            let dirs = items.iter().filter(|i| i.entry.is_dir).count();
            return json_response(Directory {
                info: data,
                sorting,
                num_dirs: dirs,
                num_files: items.len() - dirs,
                items,
            });
        } else if token.is_some() {
            return json_response(data);
        } else if !self.user.perm.download {
            if !r.param("checksum").is_empty() || r.header("x-encoding") == "true" {
                return Err(Error(Code::ACCEPTED));
            }
        } else if r.header("x-encoding") == "true"
            && (data["type"] == "text" || (csv && data["type"] == "textImmutable"))
        {
            let size = data["size"].as_u64().ok_or(SERVER)?;
            if csv && size > 5 << 20 {
                return json_response(data);
            }
            let source = File::open(file)?;
            if source.metadata()?.len() != size {
                return Err(CONFLICT);
            }
            let body =
                tokio_util::io::ReaderStream::new(tokio::fs::File::from_std(source).take(size));
            return Ok((
                [
                    ("content-type", "application/octet-stream"),
                    ("content-length", &size.to_string()),
                ],
                Body::from_stream(body),
            )
                .into_response());
        } else if r.header("x-encoding") != "true" && !r.param("checksum").is_empty() {
            let algo = r.param("checksum");
            let checksum = match algo {
                "md5" => hash::<md5::Md5>(&file)?,
                "sha1" => hash::<sha1::Sha1>(&file)?,
                "sha256" => hash::<sha2::Sha256>(&file)?,
                "sha512" => hash::<sha2::Sha512>(&file)?,
                _ => return Err(BAD),
            };
            data["checksums"] = json!({(algo):checksum});
        } else if r.header("x-preview") != "metadata"
            && (data["type"] == "text" || data["type"] == "textImmutable")
        {
            let size = data["size"].as_u64().unwrap_or_default();
            if size > 0 && size <= 10 << 20 && !csv {
                let mut bytes = Vec::with_capacity(size as usize);
                File::open(file)?.take(size).read_to_end(&mut bytes)?;
                data["content"] = json!(go_text(&bytes));
            }
        }
        json_response(data)
    }
    pub fn download(&self, r: &Request, path: &str) -> Result<Response> {
        if !self.user.perm.download {
            return Err(Error(Code::ACCEPTED));
        }
        let file = self.path(path)?;
        if file.is_dir() {
            return crate::archive::download(self, r, path);
        }
        let name = file.file_name().and_then(|s| s.to_str()).ok_or(BAD)?;
        let source = File::open(&file)?;
        let tag = format!(
            "\"{}\"",
            media::validator(&file, &source.metadata()?, "raw")
        );
        precondition(r, &tag, &source.metadata()?)?;
        let mut response = if r.not_modified(&tag) {
            Code::NOT_MODIFIED.into_response()
        } else {
            stream_checked(r, source, name, r.param("inline") == "true", &tag)?
        };
        response.headers_mut().insert("etag", tag.parse().unwrap());
        Ok(response)
    }
    pub fn upload_target(&self, path: &str, overwrite: bool) -> Result<PathBuf> {
        require(self.user.perm.create && path != "/")?;
        let dest = self.path(path)?;
        if dest.exists() {
            if !overwrite || dest.is_dir() {
                return Err(CONFLICT);
            }
            require(self.user.perm.modify)?;
        }
        Ok(dest)
    }

    // Search runs with a snapshot of the caller's scope and rules. Bound the
    // result queue and release the application lock before waiting on clients.
    fn search(self, path: &str, request: &Request) -> Result<Response> {
        let slot = request.search_slot.clone().ok_or(SERVER)?;
        let base = path.to_owned();
        let mut stack = match fs::read_dir(self.path(path)?) {
            Ok(dir) => vec![dir],
            Err(e)
                if matches!(
                    e.kind(),
                    io::ErrorKind::NotADirectory | io::ErrorKind::NotFound
                ) =>
            {
                vec![]
            }
            Err(e) => return Err(e.into()),
        };
        let filter = SearchFilter::parse(request.param("query"));
        let user = self.user.clone();
        let Self {
            root,
            base: scope,
            rules,
            sniff,
            external_links,
            reserved,
            ..
        } = self;
        let (tx, rx) = tokio::sync::mpsc::channel::<String>(32);
        tokio::task::spawn_blocking(move || {
            let _slot = slot;
            let tree = Tree {
                user: &user,
                root,
                base: scope,
                rules,
                sniff,
                external_links,
                reserved,
            };
            let mut parent = base.clone();
            while let Some(dir) = stack.last_mut() {
                if tx.is_closed() {
                    break;
                }
                let Some(entry) = dir.next() else {
                    stack.pop();
                    parent.truncate(parent.rfind('/').unwrap_or_default());
                    continue;
                };
                let Ok(entry) = entry else { continue };
                let Ok(name) = entry.file_name().into_string() else {
                    continue;
                };
                let child = join(&parent, &name);
                let Ok(file) = tree.path(&child) else {
                    continue;
                };
                let is_dir = file.is_dir();
                if filter.matches(&name) {
                    let row =
                        json!({"dir":is_dir,"path":child[base.len()..].trim_start_matches('/')});
                    if tx.blocking_send(format!("{row}\n")).is_err() {
                        break;
                    }
                }
                if is_dir
                    && entry.file_type().is_ok_and(|f| f.is_dir())
                    && let Ok(sub) = fs::read_dir(file)
                {
                    stack.push(sub);
                    parent = child;
                }
            }
        });
        let stream =
            futures_util::stream::unfold(rx, |mut receiver| async move {
                let line =
                    match tokio::time::timeout(std::time::Duration::from_secs(5), receiver.recv())
                        .await
                    {
                        Ok(row) => row?,
                        Err(_) => "\n".into(),
                    };
                Some((Ok::<_, io::Error>(line), receiver))
            });
        Ok((
            [("content-type", "application/x-ndjson")],
            Body::from_stream(stream),
        )
            .into_response())
    }

    fn patch(&self, app: &App, r: &Request, src: &str) -> Result<()> {
        let copy = match r.param("action") {
            "copy" => true,
            "rename" => false,
            _ => return Err(BAD),
        };
        require(if copy {
            self.user.perm.create
        } else {
            self.user.perm.rename
        })?;
        let from = self.path(src)?;
        let mut dst = clean(&decode(r.param("destination"))?).map_err(|_| BAD)?;
        require(dst != "/")?;
        if src != dst && within(&dst, src) {
            return Err(BAD);
        }
        if src == dst && !copy {
            return Ok(());
        }
        let overwrite = r.param("override") == "true";
        if overwrite {
            require(self.user.perm.modify)?;
        }
        let mut to = self.path(&dst)?;
        if to.exists() && r.param("rename") == "true" {
            let (stem, ext) = dst
                .rsplit_once('.')
                .filter(|(_, e)| !e.contains('/'))
                .map_or((dst.as_str(), String::new()), |(s, e)| (s, format!(".{e}")));
            let mut i = 1;
            loop {
                let next = format!("{stem}({i}){ext}");
                to = self.path(&next)?;
                if !to.exists() {
                    dst = next;
                    break;
                }
                i += 1;
            }
        }
        if to.exists() && (!overwrite || to.is_dir() != from.is_dir() || dst == src) {
            return Err(CONFLICT);
        }
        if within(src, &dst) {
            return Err(BAD);
        }
        if from.is_dir() {
            let real = from.canonicalize()?;
            let ancestor = to
                .ancestors()
                .find(|p| p.exists())
                .ok_or(BAD)?
                .canonicalize()?;
            if ancestor.starts_with(&real) || (to.exists() && real.starts_with(&ancestor)) {
                return Err(BAD);
            }
        }
        let mut entries = vec![];
        if from.is_dir() && (copy || !from.is_symlink()) {
            for p in self.walk(src, true, true)? {
                let target = self.path(&format!("{}{}", dst, &p[src.len()..]))?;
                entries.push((self.path(&p)?, target));
            }
        }
        let event = r.param("action");
        app.hook(self.user, &format!("before_{event}"), &from, Some(&to))?;
        let settings = &app.db.settings;
        let mut needs_copy = copy;
        if !copy {
            from.symlink_metadata()?;
            create_dir(settings, to.parent().ok_or(BAD)?)?;
            match fs::rename(&from, &to) {
                Ok(()) => {
                    sync_parent(&to)?;
                    if from.parent() != to.parent() {
                        sync_parent(&from)?;
                    }
                }
                Err(e)
                    if !from.is_symlink()
                        && matches!(
                            e.kind(),
                            io::ErrorKind::CrossesDevices | io::ErrorKind::DirectoryNotEmpty
                        ) =>
                {
                    needs_copy = true
                }
                Err(e) => return Err(e.into()),
            }
        }
        if needs_copy {
            // A recursive copy does not walk directory symlinks. Do not replace
            // links or delete a partially represented tree on a cross-device move.
            require(
                !to.is_symlink()
                    && entries
                        .iter()
                        .all(|(a, b)| !b.is_symlink() && (copy || !a.is_symlink())),
            )?;
            let copy_file = |a: &Path, b: &Path| -> Result<()> {
                write_file(settings, b, File::open(a)?, overwrite)?;
                #[cfg(unix)]
                {
                    use std::os::unix::fs::PermissionsExt;
                    let mode = a.metadata()?.permissions().mode() & 0o777;
                    fs::set_permissions(b, fs::Permissions::from_mode(mode))?;
                }
                Ok(())
            };
            if from.is_dir() {
                #[cfg(not(unix))]
                fn copy_dir(_: &Path, b: &Path) -> io::Result<()> {
                    fs::create_dir_all(b)
                }
                #[cfg(unix)]
                fn copy_dir(a: &Path, b: &Path) -> io::Result<()> {
                    use std::os::unix::fs::{DirBuilderExt, PermissionsExt};
                    fs::DirBuilder::new()
                        .recursive(true)
                        .mode(a.metadata()?.permissions().mode() & 0o777)
                        .create(b)
                }
                copy_dir(&from, &to)?;
                for (a, b) in &entries {
                    if a.is_dir() {
                        copy_dir(a, b)?;
                    } else {
                        copy_file(a, b)?;
                    }
                }
            } else {
                copy_file(&from, &to)?;
            }
            if !copy {
                if from.is_dir() {
                    // Remove only entries that were copied. A concurrent addition
                    // must cause a non-empty directory error, never be discarded.
                    for (a, _) in entries.iter().rev() {
                        if a.is_dir() {
                            fs::remove_dir(a)?;
                        } else {
                            fs::remove_file(a)?;
                        }
                    }
                    fs::remove_dir(&from)?;
                } else {
                    fs::remove_file(&from)?;
                }
            }
        }
        app.hook(self.user, &format!("after_{event}"), &from, Some(&to))
    }
}

fn hash<D: sha2::Digest + Write>(path: &Path) -> Result<String> {
    let mut digest = D::new();
    io::copy(&mut File::open(path)?, &mut digest)?;
    Ok(digest
        .finalize()
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect())
}

#[cfg(not(unix))]
pub fn create_dir(_: &Value, path: &Path) -> io::Result<()> {
    fs::create_dir_all(path)
}

#[cfg(unix)]
pub fn create_dir(settings: &Value, path: &Path) -> io::Result<()> {
    use std::os::unix::fs::DirBuilderExt;
    let mode = settings["dirMode"]
        .as_u64()
        .filter(|m| *m > 0)
        .unwrap_or(0o750) as u32
        & 0o777;
    // Sync each newly created directory entry before acknowledging writes
    // beneath it. Existing prefixes do not need to be flushed again.
    if path.is_dir() {
        return Ok(());
    }
    let missing = path
        .ancestors()
        .take_while(|p| !p.is_dir())
        .collect::<Vec<_>>();
    fs::DirBuilder::new()
        .recursive(true)
        .mode(mode)
        .create(path)?;
    for dir in missing {
        sync_parent(dir)?;
    }
    Ok(())
}

// Directory handles cannot be flushed with std::fs on Windows.
#[cfg(not(unix))]
pub fn sync_parent(_: &Path) -> io::Result<()> {
    Ok(())
}

#[cfg(unix)]
pub fn sync_parent(path: &Path) -> io::Result<()> {
    let parent = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
    File::open(parent)?.sync_all()
}

#[cfg(unix)]
fn new_file_permissions(settings: &Value) -> fs::Permissions {
    use std::os::unix::fs::PermissionsExt;
    let mode = settings["fileMode"]
        .as_u64()
        .filter(|m| *m > 0)
        .unwrap_or(0o640);
    fs::Permissions::from_mode(mode as u32 & 0o777)
}

// The staged file has no directory entry. Linux can publish an O_TMPFILE
// atomically without copying its contents a second time. Use the portable
// no-clobber path if procfs, the mount or the filesystem lacks support.
pub fn publish_staged(settings: &Value, path: &Path, mut file: &File) -> Result<()> {
    #[cfg(target_os = "linux")]
    if path.parent().is_some_and(Path::is_dir) {
        use rustix::fs::{AtFlags, CWD, linkat};
        use std::os::fd::AsRawFd;
        use std::os::unix::fs::MetadataExt;
        if file.metadata()?.nlink() != 0 {
            return Err(CONFLICT);
        }
        file.set_permissions(new_file_permissions(settings))?;
        file.sync_all()?;
        let source = format!("/proc/self/fd/{}", file.as_raw_fd());
        match linkat(CWD, source, CWD, path, AtFlags::SYMLINK_FOLLOW) {
            Ok(()) => return Ok(sync_parent(path)?),
            Err(rustix::io::Errno::EXIST) => return Err(CONFLICT),
            Err(_) => (),
        }
    }
    file.rewind()?;
    write_file(settings, path, file, false)
}

pub fn write_file(settings: &Value, path: &Path, source: impl Read, overwrite: bool) -> Result<()> {
    publish(settings, path, source, overwrite, |_| Ok(()))
}

pub fn publish(
    settings: &Value,
    path: &Path,
    mut source: impl Read,
    overwrite: bool,
    before_rename: impl FnOnce(&fs::Metadata) -> Result<()>,
) -> Result<()> {
    // Editing a link updates its target. Atomic replacement must leave the
    // link in place, unlike deletion and rename.
    let resolved;
    let path = if overwrite && path.is_symlink() {
        resolved = path.canonicalize()?;
        resolved.as_path()
    } else {
        path
    };
    let parent = path.parent().ok_or(BAD)?;
    create_dir(settings, parent)?;
    let mut tmp = tempfile::NamedTempFile::new_in(parent)?;
    // The reader can be a large staged transfer behind a trait object.
    // Avoid a pair of system calls per 8 KiB.
    {
        let mut writer = io::BufWriter::with_capacity(256 << 10, &mut tmp);
        io::copy(&mut source, &mut writer)?;
        writer.flush()?;
    }
    #[cfg(unix)]
    if overwrite && path.is_file() {
        tmp.as_file()
            .set_permissions(path.metadata()?.permissions())?;
    } else {
        tmp.as_file()
            .set_permissions(new_file_permissions(settings))?;
    }
    tmp.as_file().sync_all()?;
    before_rename(&tmp.as_file().metadata()?)?;
    if overwrite {
        tmp.persist(path)
    } else {
        tmp.persist_noclobber(path)
    }
    .map_err(|e| e.error)?;
    sync_parent(path)?;
    Ok(())
}

pub fn precondition(r: &Request, tag: &str, meta: &fs::Metadata) -> Result<()> {
    let condition = r.header("if-match");
    let pass = if condition.is_empty() {
        httpdate::parse_http_date(r.header("if-unmodified-since")).map_or(true, |date| {
            meta.modified()
                .is_ok_and(|mtime| mtime < date + std::time::Duration::from_secs(1))
        })
    } else {
        condition
            .split(',')
            .any(|t| matches!(t.trim(), "*") || t.trim() == tag)
    };
    if pass {
        Ok(())
    } else {
        Err(Error(Code::PRECONDITION_FAILED))
    }
}

fn modified(headers: &mut HeaderMap, meta: &fs::Metadata) {
    if let Ok(time) = meta.modified()
        && let Ok(dur) = time.duration_since(std::time::UNIX_EPOCH)
        && dur.as_secs() < 253402300800
    {
        headers.insert(
            "last-modified",
            httpdate::fmt_http_date(time).parse().unwrap(),
        );
    }
}

fn transfer_headers(
    r: &Request,
    size: u64,
    name: &str,
    inline: bool,
    etag: &str,
    content: &str,
) -> Result<(Code, HeaderMap, u64, u64)> {
    let mut start = 0;
    let mut len = size;
    let mut status = Code::OK;
    let mut headers = HeaderMap::new();
    let if_range = r.header("if-range");
    let requested = r.header("range");
    // The Go service ignores multi-range requests and stale If-Range validators.
    if !requested.is_empty()
        && !(requested.starts_with("bytes=") && requested.contains(','))
        && (if_range.is_empty() || if_range == etag)
    {
        let invalid = || Error(Code::RANGE_NOT_SATISFIABLE);
        let bounds = requested.strip_prefix("bytes=").ok_or_else(invalid)?.trim();
        if !bounds.is_empty() {
            let (a, b) = bounds.split_once('-').ok_or_else(invalid)?;
            let (a, b) = (a.trim(), b.trim());
            let number = |s: &str| {
                s.parse::<i64>()
                    .ok()
                    .and_then(|n| u64::try_from(n).ok())
                    .ok_or_else(invalid)
            };
            if a.is_empty() {
                if b.starts_with('-') {
                    return Err(invalid());
                }
                len = number(b)?.min(size);
                start = size - len;
            } else {
                start = number(a)?;
                if start >= size {
                    if size > 0 {
                        headers.insert("content-range", format!("bytes */{size}").parse().unwrap());
                        return Ok((Code::RANGE_NOT_SATISFIABLE, headers, 0, 0));
                    }
                    // ServeContent ignores an out-of-bounds start on an empty file.
                    start = 0;
                } else {
                    let end = if b.is_empty() {
                        size - 1
                    } else {
                        number(b)?.min(size - 1)
                    };
                    len = end.checked_sub(start).ok_or_else(invalid)? + 1;
                }
            }
            if a.is_empty() || size > 0 {
                status = Code::PARTIAL_CONTENT;
                // Go represents an empty suffix with an inclusive end of -1.
                let end = i128::from(start) + i128::from(len) - 1;
                headers.insert(
                    "content-range",
                    format!("bytes {start}-{end}/{size}").parse().unwrap(),
                );
            }
        }
    }
    let disposition = if inline { "inline" } else { "attachment" };
    const ESCAPE: &percent_encoding::AsciiSet = &percent_encoding::NON_ALPHANUMERIC
        .remove(b'-')
        .remove(b'_')
        .remove(b'.')
        .remove(b'~')
        .remove(b'+')
        .remove(b'$')
        .remove(b'&')
        .remove(b':')
        .remove(b'=')
        .remove(b'@');
    let name = percent_encoding::utf8_percent_encode(name, ESCAPE);
    headers.insert(
        "content-disposition",
        format!("{disposition}; filename*=utf-8''{name}")
            .parse()
            .map_err(|_| BAD)?,
    );
    headers.insert("content-type", content.parse().map_err(|_| BAD)?);
    headers.insert("content-length", len.into());
    headers.insert("accept-ranges", "bytes".parse().unwrap());
    Ok((status, headers, start, len))
}

pub fn media_response(
    r: &Request,
    file: &Path,
    etag: &str,
    mime: &str,
    bytes: Vec<u8>,
) -> Result<Response> {
    let inline = r.param("inline") == "true";
    let name = file.file_name().and_then(|n| n.to_str()).ok_or(BAD)?;
    let content = if inline || mime == "text/vtt" {
        mime
    } else {
        "application/octet-stream"
    };
    let (status, mut headers, start, len) =
        transfer_headers(r, bytes.len() as u64, name, inline, etag, content)?;
    headers.insert("etag", etag.parse().map_err(|_| BAD)?);
    modified(&mut headers, &file.metadata()?);
    let body = Bytes::from(bytes).slice(start as usize..(start + len) as usize);
    Ok((status, headers, body).into_response())
}

pub fn stream(r: &Request, file: File, name: &str, inline: bool) -> Result<Response> {
    stream_checked(r, file, name, inline, "")
}
fn stream_checked(
    r: &Request,
    mut file: File,
    name: &str,
    inline: bool,
    etag: &str,
) -> Result<Response> {
    let meta = file.metadata()?;
    let size = meta.len();
    let content = if inline {
        mime_guess::from_path(name)
            .first_or_octet_stream()
            .to_string()
    } else {
        "application/octet-stream".into()
    };
    let content = if content.starts_with("text/") {
        format!("{content}; charset=utf-8")
    } else {
        content
    };
    let (status, mut headers, start, len) =
        transfer_headers(r, size, name, inline, etag, &content)?;
    if !etag.is_empty() {
        modified(&mut headers, &meta);
    }
    file.seek(SeekFrom::Start(start))?;
    // Already on a blocking worker. Avoid a thread handoff for every 4 KiB.
    if len <= 64 << 10 {
        let mut data = vec![0; len as usize];
        file.read_exact(&mut data)?;
        return Ok((status, headers, data).into_response());
    }
    let stream = tokio_util::io::ReaderStream::with_capacity(
        tokio::fs::File::from_std(file).take(len),
        if len >= 1 << 20 { 256 << 10 } else { 64 << 10 },
    );
    Ok((status, headers, Body::from_stream(stream)).into_response())
}

impl App {
    pub fn read_files(&self, r: &Request, user: &User, area: &str, path: &str) -> Result<Response> {
        let tree = Tree::new(self, user, "/")?;
        match area {
            "resources" if path == "/recursive" || path.starts_with("/recursive/") => {
                let dir = clean(&path["/recursive".len()..]).map_err(|_| BAD)?;
                tree.recursive(r, &dir)
            }
            "resources" => tree.resource(r, path, None),
            "usage" => {
                let file = tree.path(path)?;
                if !file.metadata()?.is_dir() {
                    return json_response(json!({"total":0,"used":0}));
                }
                let total = fs2::total_space(&file)?;
                json_response(json!({"total":total,"used":total-fs2::free_space(file)?}))
            }
            "raw" => tree.download(r, path),
            "subtitle" => media::subtitle(r, &tree, path),
            "preview" => media::preview(&self.runtime, r, &tree, path),
            "search" => tree.search(path, r),
            _ => Err(MISSING),
        }
    }
    pub fn write_files(&mut self, r: &Request, user: &User, path: &str) -> Result<Response> {
        let tree = Tree::new(self, user, "/")?;
        require(path != "/")?;
        let dest = tree.path(path)?;
        match r.method {
            Method::POST if r.route.ends_with('/') => {
                require(user.perm.create)?;
                self.hook(user, "before_upload", &dest, None)?;
                create_dir(&self.db.settings, &dest)?;
                self.hook(user, "after_upload", &dest, None)?;
            }
            Method::POST => {
                let overwrite = r.param("override") == "true";
                tree.upload_target(path, overwrite)?;
                self.hook(user, "before_upload", &dest, None)?;
                if !overwrite && let Some((file, _)) = &r.staged {
                    publish_staged(&self.db.settings, &dest, file)?;
                } else {
                    write_file(&self.db.settings, &dest, r.reader(), overwrite)?;
                }
                self.hook(user, "after_upload", &dest, None)?;
            }
            Method::PUT => {
                if r.route.ends_with('/') {
                    return Err(Error(Code::METHOD_NOT_ALLOWED));
                }
                require(user.perm.modify)?;
                if !dest.is_file() {
                    return Err(MISSING);
                }
                self.hook(user, "before_save", &dest, None)?;
                write_file(&self.db.settings, &dest, r.reader(), true)?;
                self.hook(user, "after_save", &dest, None)?;
            }
            Method::DELETE => {
                require(user.perm.delete)?;
                if dest.is_dir() && !dest.is_symlink() {
                    tree.walk(path, true, true)?;
                }
                self.hook(user, "before_delete", &dest, None)?;
                let mut db = self.db.clone();
                db.shares
                    .retain(|l| !within(&join(&l.scope, &l.path), &join(&user.scope, path)));
                if self.db.shares.len() != db.shares.len() {
                    self.commit(db)?;
                }
                if dest.is_dir() && !dest.is_symlink() {
                    fs::remove_dir_all(&dest)?;
                } else {
                    fs::remove_file(&dest)?;
                }
                sync_parent(&dest)?;
                self.hook(user, "after_delete", &dest, None)?;
                return Ok(Code::NO_CONTENT.into_response());
            }
            Method::PATCH => tree.patch(self, r, path)?,
            _ => return Err(BAD),
        }
        if matches!(r.method, Method::PUT | Method::POST) && dest.is_file() {
            return Ok((
                [(
                    "etag",
                    format!("\"{}\"", media::validator(&dest, &dest.metadata()?, "raw")),
                )],
                "200 OK\n",
            )
                .into_response());
        }
        ok()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn go_text_detection_allows_truncated_utf8_only_at_the_end() {
        assert!(text_header(b"ending\xe4\xb8"));
        assert_eq!(go_text(b"ending\xe4\xb8"), "ending��");
        assert!(!text_header(b"inside\xfftext"));
        assert!(!text_header(b"binary\0data"));
        assert!(!text_header(b"five\xff\xff\xff\xff\xff"));
    }

    #[test]
    fn range_bounds_and_conditional_requests() {
        let mut req = Request {
            tus_path: None,
            method: Method::GET,
            route: "raw/a.txt".into(),
            headers: HeaderMap::new(),
            query: HashMap::new(),
            body: Bytes::new(),
            staged: None,
            chunk: None,
            cancel: Default::default(),
            search_slot: None,
        };
        let transfer = |r: &Request, size| {
            transfer_headers(r, size, "a.txt", false, "current", "text/plain").unwrap()
        };
        req.headers.insert("range", "bytes=20-".parse().unwrap());
        let (status, headers, _, len) = transfer(&req, 10);
        assert_eq!((status, len), (Code::RANGE_NOT_SATISFIABLE, 0));
        assert_eq!(headers["content-range"], "bytes */10");
        assert_eq!(transfer(&req, 0).0, Code::OK);
        req.headers.insert("range", "bytes=-20".parse().unwrap());
        assert_eq!(transfer(&req, 10).3, 10);
        req.headers.insert("range", "bytes=2-3".parse().unwrap());
        req.headers.insert("if-range", "stale".parse().unwrap());
        assert_eq!(transfer(&req, 10).0, Code::OK);
        req.headers.insert("if-range", "current".parse().unwrap());
        assert_eq!(transfer(&req, 10).3, 2);
    }

    #[cfg(unix)]
    #[test]
    fn only_regular_files_and_directories_are_served() {
        let temp = tempfile::tempdir().unwrap();
        fs::create_dir(temp.path().join("real")).unwrap();
        std::os::unix::fs::symlink("real", temp.path().join("link")).unwrap();
        assert!(resolve(temp.path(), "/real/new").is_ok());
        assert!(resolve(temp.path(), "/link/new").is_err());
    }

    #[test]
    fn rejected_publication_preserves_the_previous_version() {
        let temp = tempfile::tempdir().unwrap();
        let path = temp.path().join("target");
        fs::write(&path, b"original").unwrap();
        let result = publish(&Value::Null, &path, &b"next"[..], true, |_| Err(SERVER));
        assert!(result.is_err());
        assert_eq!(fs::read(&path).unwrap(), b"original");
        assert_eq!(temp.path().read_dir().unwrap().count(), 1);
    }

    #[test]
    fn staged_file_is_published_only_once() {
        let temp = tempfile::tempdir().unwrap();
        let path = temp.path().join("file");
        for (index, data) in [b"one", b"two"].iter().enumerate() {
            let mut staged = tempfile::tempfile_in(temp.path()).unwrap();
            staged.write_all(*data).unwrap();
            let result = publish_staged(&Value::Null, &path, &staged);
            if index == 0 {
                result.unwrap();
            } else {
                assert_eq!(result.unwrap_err().0, Code::CONFLICT);
            }
        }
        assert_eq!(fs::read(&path).unwrap(), b"one");
    }

    #[test]
    fn conflicting_upload_preserves_old_file() {
        let temp = tempfile::tempdir().unwrap();
        let path = temp.path().join("file");
        write_file(&Value::Null, &path, "first".as_bytes(), false).unwrap();
        assert!(write_file(&Value::Null, &path, "second".as_bytes(), false).is_err());
        assert_eq!(fs::read_to_string(&path).unwrap(), "first");
        write_file(&Value::Null, &path, "second".as_bytes(), true).unwrap();
        assert_eq!(fs::read_to_string(&path).unwrap(), "second");
    }
}
