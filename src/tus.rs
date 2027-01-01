use super::*;
use files::{Tree, write_file};
use sha2::{Digest, Sha256};
use std::{
    io::{Read, Seek, SeekFrom},
    time::Duration,
};

const BUSY: Error = Error(Code::SERVICE_UNAVAILABLE);
const TTL: u64 = 180;

#[derive(Clone, serde::Serialize, serde::Deserialize)]
pub struct Upload {
    pub sid: String,
    pub owner: u64,
    team: u64,
    path: String,
    overwrite: bool,
    length: u64,
    pub expires: i64,
    // Absent on entries created by 0.5.
    #[serde(default)]
    generation: String,
    #[serde(default)]
    committed: Option<u64>,
    #[serde(default)]
    publishing: Option<(u64, u64, i64, i64)>,
    #[serde(skip)]
    file: Option<Arc<File>>,
}

// Redis holds only upload metadata. Partial bytes stay outside the served
// tree, on the same shared volume as the Rust state file.
pub struct SharedCache {
    client: redis::Client,
    directory: PathBuf,
    transaction: PathBuf,
}

impl SharedCache {
    pub fn connect(url: &str, path: &Path) -> anyhow::Result<Self> {
        let client =
            redis::Client::open(url).map_err(|_| anyhow::anyhow!("invalid Redis configuration"))?;
        let directory = path.with_added_extension("uploads");
        fs::create_dir_all(&directory)?;
        files::sync_parent(&directory)?;
        ensure!(!directory.is_symlink(), "invalid upload directory");
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            fs::set_permissions(&directory, fs::Permissions::from_mode(0o700))?;
        }
        let cache = Self {
            client,
            directory,
            transaction: path.with_added_extension("transaction"),
        };
        let mut c = connection(&cache.client).map_err(|_| anyhow::anyhow!("Redis unavailable"))?;
        redis::cmd("PING")
            .query::<String>(&mut c)
            .map_err(|_| anyhow::anyhow!("Redis unavailable"))?;
        Ok(cache)
    }
    pub fn guard(&self) -> Result<File> {
        let f = File::options()
            .read(true)
            .write(true)
            .create(true)
            .truncate(false)
            .open(&self.transaction)?;
        f.lock()?;
        Ok(f)
    }
    fn get(&self, key: &str, dest: &Path) -> Result<Upload> {
        let data = redis::cmd("GETEX")
            .arg(format!("filebrowser:rust:upload:{key}"))
            .arg("EX")
            .arg(TTL)
            .query::<Option<Vec<u8>>>(&mut connection(&self.client)?)
            .map_err(|_| BUSY)?
            .ok_or(MISSING)?;
        let mut up: Upload = serde_json::from_slice(&data).map_err(|_| BUSY)?;
        let path = self.directory.join(up.filename(key)?);
        // Power can be lost between the durable rename and Redis DEL. Never
        // turn an already published upload back into a resumable overwrite.
        if let Some(id) = up.publishing
            && dest
                .metadata()
                .is_ok_and(|m| identity(&m) == id && m.len() == up.length)
        {
            self.complete(key, Some(&up))?;
            return Err(MISSING);
        }
        up.file = Some(Arc::new(File::options().read(true).write(true).open(path)?));
        Ok(up)
    }
    fn save(&self, key: &str, up: &Upload) -> Result<()> {
        let data = serde_json::to_vec(up).map_err(|_| SERVER)?;
        redis::cmd("SET")
            .arg(format!("filebrowser:rust:upload:{key}"))
            .arg(data)
            .arg("EX")
            .arg(TTL)
            .query::<()>(&mut connection(&self.client)?)
            .map_err(|_| BUSY)
    }
    fn register(&self, key: &str, up: &mut Upload) -> Result<()> {
        // Persist the new generation before switching Redis. A failed reset
        // must never attach an old partial file to the new length or owner.
        up.generation = random();
        up.committed = Some(0);
        let path = self.directory.join(up.filename(key)?);
        let file = File::create_new(&path)?;
        file.sync_all()?;
        files::sync_parent(&path)?;
        self.save(key, up)
    }
    fn complete(&self, key: &str, up: Option<&Upload>) -> Result<()> {
        redis::cmd("DEL")
            .arg(format!("filebrowser:rust:upload:{key}"))
            .query::<usize>(&mut connection(&self.client)?)
            .map_err(|_| BUSY)?;
        if let Some(up) = up {
            let path = self.directory.join(up.filename(key)?);
            match fs::remove_file(&path) {
                Ok(()) => files::sync_parent(&path)?,
                Err(e) if e.kind() == io::ErrorKind::NotFound => (),
                Err(e) => return Err(e.into()),
            }
        }
        Ok(())
    }
    pub fn prune(&self) -> Result<()> {
        let _guard = self.guard()?;
        let mut conn = connection(&self.client)?;
        for entry in fs::read_dir(&self.directory)? {
            let entry = entry?;
            let filename = entry.file_name();
            let Some(name) = filename.to_str() else {
                continue;
            };
            let (k, generation) = name.split_once('.').unwrap_or((name, ""));
            if k.len() != 64
                || !k.bytes().all(|b| b.is_ascii_hexdigit())
                || (!generation.is_empty() && !valid_generation(generation))
            {
                continue;
            }
            let data = redis::cmd("GET")
                .arg(format!("filebrowser:rust:upload:{k}"))
                .query::<Option<Vec<u8>>>(&mut conn)
                .map_err(|_| BUSY)?;
            let current = data
                .map(|bytes| serde_json::from_slice::<Upload>(&bytes))
                .transpose()
                .map_err(|_| BUSY)?;
            if current.is_none_or(|u| u.generation != generation) {
                let held = File::options().read(true).write(true).open(entry.path())?;
                if held.try_lock().is_ok() {
                    fs::remove_file(entry.path())?;
                }
            }
        }
        Ok(())
    }
}

// Hold only the destination during network I/O. For local uploads the extra
// Arc marks an outstanding writer. Redis replicas use an exclusive file lock
// on a separate open description, released automatically on cancellation.
pub struct Chunk {
    file: Arc<File>,
    pub remaining: u64,
    refresh: Option<(redis::Client, String)>,
}

impl Chunk {
    pub async fn maintain(&self) -> Error {
        if self.refresh.is_none() {
            return std::future::pending().await;
        }
        loop {
            tokio::time::sleep(Duration::from_secs(TTL / 3)).await;
            if let Err(err) = self.keep_alive().await {
                return err;
            }
        }
    }
    async fn keep_alive(&self) -> Result<()> {
        if let Some((client, key)) = self.refresh.clone() {
            tokio::task::spawn_blocking(move || {
                let mut c = connection(&client)?;
                let ok = redis::cmd("EXPIRE")
                    .arg(format!("filebrowser:rust:upload:{key}"))
                    .arg(TTL)
                    .query::<bool>(&mut c)
                    .map_err(|_| BUSY)?;
                if !ok {
                    return Err(MISSING);
                }
                Ok(())
            })
            .await
            .map_err(|_| SERVER)??;
        }
        Ok(())
    }
}

fn valid_generation(s: &str) -> bool {
    s.len() == 32 && s.bytes().all(|b| b.is_ascii_alphanumeric())
}

#[cfg(windows)]
fn identity(m: &fs::Metadata) -> (u64, u64, i64, i64) {
    use std::os::windows::fs::MetadataExt;
    (
        m.creation_time(),
        m.file_size(),
        m.last_write_time() as i64,
        0,
    )
}

#[cfg(unix)]
fn identity(m: &fs::Metadata) -> (u64, u64, i64, i64) {
    use std::os::unix::fs::MetadataExt;
    (m.dev(), m.ino(), m.mtime(), m.mtime_nsec())
}

impl Upload {
    fn filename(&self, key: &str) -> Result<String> {
        if self.generation.is_empty() {
            Ok(key.to_owned())
        } else if valid_generation(&self.generation) {
            Ok(format!("{key}.{}", self.generation))
        } else {
            Err(BUSY)
        }
    }

    pub fn active(&self, time: i64) -> bool {
        self.expires > time || self.file.as_ref().is_some_and(|f| Arc::strong_count(f) > 1)
    }

    fn checked_file(&self, shared: bool, held: Option<&Chunk>) -> Result<&Arc<File>> {
        let file = self.file.as_ref().ok_or(MISSING)?;
        if let Some(held) = held {
            #[cfg(windows)]
            if !Arc::ptr_eq(&held.file, file) {
                return Err(CONFLICT);
            }
            #[cfg(unix)]
            {
                use std::os::unix::fs::MetadataExt;
                let old = held.file.metadata()?;
                let current = file.metadata()?;
                if (old.dev(), old.ino()) != (current.dev(), current.ino()) {
                    return Err(CONFLICT);
                }
            }
        } else if shared {
            file.try_lock().map_err(|e| match e {
                fs::TryLockError::WouldBlock => CONFLICT,
                fs::TryLockError::Error(_) => BUSY,
            })?;
        } else if Arc::strong_count(file) > 1 {
            return Err(CONFLICT);
        }
        // A killed writer may have appended bytes that were never synced
        // and acknowledged. Only repair the tail under the upload lock.
        if shared && let Some(committed) = self.committed {
            let actual = file.metadata()?.len();
            if actual < committed || committed > self.length {
                return Err(BUSY);
            }
            if actual > committed {
                file.set_len(committed)?;
                file.sync_data()?;
            }
        }
        Ok(file)
    }
}

fn connection(client: &redis::Client) -> Result<redis::Connection> {
    let timeout = Duration::from_secs(4);
    let c = client
        .get_connection_with_timeout(timeout)
        .map_err(|_| BUSY)?;
    c.set_read_timeout(Some(timeout)).map_err(|_| BUSY)?;
    c.set_write_timeout(Some(timeout)).map_err(|_| BUSY)?;
    Ok(c)
}

fn key(db: &Database, dest: &Path) -> Result<String> {
    Ok(format!(
        "{:x}",
        Sha256::digest(serde_json::to_vec(&(&db.signing_key, dest)).map_err(|_| BAD)?)
    ))
}

// Keep concrete File types so std can use kernel-assisted copying for
// disk-backed chunks. Never checkpoint a short copy as an accepted chunk.
fn copy_chunk(r: &Request, mut file: &File) -> io::Result<()> {
    let copied = if let Some((staged, _)) = &r.staged {
        io::copy(&mut &*staged, &mut file)?
    } else {
        io::copy(&mut &r.body[..], &mut file)?
    };
    if copied != r.len() {
        return Err(io::ErrorKind::UnexpectedEof.into());
    }
    Ok(())
}

fn validate_offset(start: i64, offset: u64, length: u64) -> Result<u64> {
    if start > length as i64 {
        return Err(BAD);
    }
    if u64::try_from(start).ok() != Some(offset) {
        return Err(CONFLICT);
    }
    length.checked_sub(offset).ok_or(CONFLICT)
}

impl App {
    pub fn begin_chunk(&mut self, r: &Request) -> Result<Chunk> {
        let s = self.session(r)?;
        let user = self.effective(s.id, s.team)?;
        let path = clean(r.route.strip_prefix("tus/").ok_or(BAD)?).map_err(|_| BAD)?;
        require(user.perm.create && path != "/")?;
        let dest = Tree::new(self, &user, "/")?.path(&path)?;
        if r.header("content-type") != "application/offset+octet-stream" {
            return Err(Error(Code::UNSUPPORTED_MEDIA_TYPE));
        }
        let start = r.header("upload-offset").parse::<i64>().map_err(|_| BAD)?;
        if dest.is_dir() {
            return Err(BAD);
        }
        let key = key(&self.db, &dest)?;
        let cache = self.runtime.redis.as_ref();
        let shared;
        let up = if let Some(c) = cache {
            shared = c.get(&key, &dest)?;
            &shared
        } else {
            let up = self
                .uploads
                .get_mut(&key)
                .filter(|u| u.active(now()))
                .ok_or(MISSING)?;
            up.expires = now() + TTL as i64;
            &*up
        };
        require(up.owner == s.id && up.team == s.team && up.path == path)?;
        let file = up.checked_file(cache.is_some(), None)?;
        let remaining = validate_offset(start, file.metadata()?.len(), up.length)?;
        if r.header("content-length")
            .parse::<u64>()
            .is_ok_and(|n| n > remaining)
        {
            return Err(Error(Code::PAYLOAD_TOO_LARGE));
        }
        Ok(Chunk {
            file: file.clone(),
            remaining,
            refresh: cache.map(|c| (c.client.clone(), key)),
        })
    }

    pub fn tus(&mut self, r: &Request, s: &Session, user: &User, path: &str) -> Result<Response> {
        require(
            path != "/"
                && if r.method == Method::DELETE {
                    user.perm.delete
                } else {
                    user.perm.create
                },
        )?;
        let tree = Tree::new(self, user, "/")?;
        let dest = tree.path(path)?;
        let key = key(&self.db, &dest)?;
        let mut headers = HeaderMap::new();
        let cache = self.runtime.redis.as_ref();
        if r.method == Method::POST {
            let length = r
                .header("upload-length")
                .parse::<i64>()
                .ok()
                .filter(|v| *v >= 0)
                .ok_or(BAD)? as u64;
            let overwrite = r.param("override") == "true";
            if dest.is_dir() {
                return Err(BAD);
            }
            tree.upload_target(path, overwrite)?;
            let time = now();
            self.uploads.retain(|_, up| up.active(time));
            let shared;
            let existing = if let Some(c) = cache {
                shared = match c.get(&key, &dest) {
                    Ok(up) => Some(up),
                    Err(Error(Code::NOT_FOUND)) => None,
                    Err(e) => return Err(e),
                };
                shared.as_ref()
            } else {
                self.uploads.get(&key)
            };
            if let Some(up) = existing {
                if !overwrite {
                    return Err(CONFLICT);
                }
                require(user.perm.modify && up.owner == s.id && up.team == s.team)?;
                up.checked_file(cache.is_some(), None)?;
            }
            files::create_dir(&self.db.settings, dest.parent().ok_or(BAD)?)?;
            if existing.is_none() && length > 0 && self.uploads.len() >= 1024 {
                return Err(Error(Code::TOO_MANY_REQUESTS));
            }
            let mut up = Upload {
                owner: s.id,
                sid: s.sid.clone(),
                team: s.team,
                path: path.into(),
                overwrite,
                length,
                expires: now() + TTL as i64,
                generation: String::new(),
                committed: None,
                publishing: None,
                file: None,
            };
            if length == 0 {
                if let Some(cache) = cache {
                    cache.complete(&key, existing)?;
                } else {
                    self.uploads.remove(&key);
                }
                self.finish_upload(user, &dest, io::empty(), overwrite)?;
            } else if let Some(cache) = cache {
                cache.register(&key, &mut up)?;
            } else {
                up.file = Some(Arc::new(tempfile::tempfile_in(dest.parent().ok_or(BAD)?)?));
                self.uploads.insert(key, up);
            }
            const ESCAPE: &percent_encoding::AsciiSet = &percent_encoding::NON_ALPHANUMERIC
                .remove(b'.')
                .remove(b'-')
                .remove(b'_')
                .remove(b'~')
                .remove(b'/')
                .remove(b'+')
                .remove(b'@')
                .remove(b':')
                .remove(b'$')
                .remove(b'&')
                .remove(b'=')
                .remove(b',')
                .remove(b';');
            // Like URL.EscapedPath, retain the client's representation only
            // if it still names the exact path validated by the handler.
            let escaped = match r.tus_path.as_deref() {
                Some(raw)
                    if decode(raw)?.as_str() == path
                        && raw.split('%').skip(1).all(|s| {
                            s.as_bytes()
                                .get(..2)
                                .is_some_and(|pair| pair.iter().all(u8::is_ascii_hexdigit))
                        }) =>
                {
                    raw.to_owned()
                }
                _ => percent_encoding::utf8_percent_encode(path, ESCAPE).to_string(),
            };
            headers.insert(
                "location",
                format!("{}/api/tus{escaped}", self.base_url)
                    .parse()
                    .map_err(|_| BAD)?,
            );
            return Ok((Code::CREATED, headers).into_response());
        }
        let mut shared;
        let up = if let Some(cache) = cache {
            shared = cache.get(&key, &dest).map_err(|err| {
                if err.0 == BUSY.0 && matches!(r.method, Method::HEAD | Method::GET) {
                    Error(Code::LOCKED)
                } else {
                    err
                }
            })?;
            &mut shared
        } else {
            self.uploads
                .get_mut(&key)
                .filter(|u| u.active(now()))
                .ok_or(MISSING)?
        };
        require(up.owner == s.id && up.team == s.team && up.path == path)?;
        up.expires = now() + TTL as i64;
        let length = up.length;
        let overwrite = up.overwrite;
        let handle = up
            .checked_file(cache.is_some(), r.chunk.as_ref())
            .map_err(|err| {
                if err.0 == Code::CONFLICT && matches!(r.method, Method::HEAD | Method::GET) {
                    Error(Code::LOCKED)
                } else {
                    err
                }
            })?
            .clone();
        let mut file = handle.as_ref();
        let offset = file.metadata()?.len();
        let status = match r.method {
            Method::DELETE => {
                if let Some(cache) = cache {
                    cache.complete(&key, Some(up))?;
                } else {
                    self.uploads.remove(&key);
                }
                return Ok((Code::NO_CONTENT, headers).into_response());
            }
            Method::HEAD | Method::GET => {
                headers.insert("upload-offset", offset.into());
                headers.insert("upload-length", length.into());
                Code::OK
            }
            Method::PATCH => {
                let chunk = r.chunk.as_ref().ok_or(CONFLICT)?;
                let start = r.header("upload-offset").parse::<i64>().map_err(|_| BAD)?;
                if validate_offset(start, offset, length)? != chunk.remaining
                    || r.len() > chunk.remaining
                {
                    return Err(CONFLICT);
                }
                tree.upload_target(path, overwrite)?;
                let end = offset + r.len();
                if end == length {
                    // Keep the old resume point until publication. In particular
                    // HEAD must never report completion while the target is absent.
                    file.rewind()?;
                    let mut record = cache.map(|cache| (cache, up.clone()));
                    self.hook(user, "before_upload", &dest, None)?;
                    if record.is_none() && !overwrite && length > 2 << 20 {
                        #[cfg(unix)]
                        use std::os::unix::fs::MetadataExt;
                        file.seek(SeekFrom::Start(offset))?;
                        let result = copy_chunk(r, file)
                            .map_err(Error::from)
                            .and_then(|()| files::publish_staged(&self.db.settings, &dest, file));
                        if let Err(err) = result {
                            // A directory sync error can follow a successful
                            // link. Never truncate an already published file.
                            #[cfg(windows)]
                            file.set_len(offset)?;
                            #[cfg(unix)]
                            if file.metadata()?.nlink() == 0 {
                                file.set_len(offset)?;
                            } else {
                                self.uploads.remove(&key);
                            }
                            return Err(err);
                        }
                    } else {
                        files::publish(
                            &self.db.settings,
                            &dest,
                            file.chain(r.reader()),
                            overwrite,
                            |meta| {
                                if meta.len() != length {
                                    return Err(CONFLICT);
                                }
                                if let Some((cache, up)) = &mut record {
                                    up.publishing = Some(identity(meta));
                                    cache.save(&key, up)?;
                                }
                                Ok(())
                            },
                        )?;
                    }
                    if let Some((cache, up)) = &mut record {
                        cache.complete(&key, Some(up))?;
                    } else {
                        self.uploads.remove(&key);
                    }
                    self.hook(user, "after_upload", &dest, None)?;
                } else {
                    file.seek(SeekFrom::Start(offset))?;
                    if let Err(err) = copy_chunk(r, file).and_then(|()| file.sync_data()) {
                        file.set_len(offset)?;
                        return Err(err.into());
                    }
                    if let Some(cache) = cache {
                        up.committed = Some(end);
                        up.publishing = None;
                        cache.save(&key, up)?;
                    }
                }
                headers.insert("upload-offset", end.into());
                Code::NO_CONTENT
            }
            _ => return Err(BAD),
        };
        Ok((status, headers).into_response())
    }
    fn finish_upload(
        &self,
        user: &User,
        dest: &Path,
        source: impl io::Read,
        overwrite: bool,
    ) -> Result<()> {
        self.hook(user, "before_upload", dest, None)?;
        write_file(&self.db.settings, dest, source, overwrite)?;
        self.hook(user, "after_upload", dest, None)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn patch_offset_bounds_match_go() {
        let max = i64::MAX as u64;
        assert_eq!(validate_offset(0, 0, max).unwrap(), max);
        assert_eq!(validate_offset(i64::MAX, max, max).unwrap(), 0);
        assert_eq!(validate_offset(-1, 0, 1).unwrap_err().0, Code::CONFLICT);
        assert_eq!(validate_offset(0, 1, 1).unwrap_err().0, Code::CONFLICT);
        assert_eq!(validate_offset(2, 1, 1).unwrap_err().0, Code::BAD_REQUEST);
    }

    fn fixture() -> Upload {
        Upload {
            sid: "session".into(),
            owner: 1,
            team: 0,
            path: "/one".into(),
            overwrite: false,
            length: 12,
            expires: 10,
            generation: String::new(),
            committed: None,
            publishing: None,
            file: Some(Arc::new(tempfile::tempfile().unwrap())),
        }
    }

    #[test]
    fn short_shared_file_cannot_be_silently_extended() {
        let mut up = fixture();
        up.committed = Some(3);
        assert_eq!(up.checked_file(true, None).unwrap_err().0, BUSY.0);
        assert_eq!(up.file.unwrap().metadata().unwrap().len(), 0);
    }

    #[test]
    fn reset_uploads_use_independent_files() {
        let mut up = fixture();
        let legacy = up.filename("key").unwrap();
        assert_eq!(legacy, "key");
        up.generation = random();
        let first = up.filename("key").unwrap();
        up.generation = random();
        assert_ne!(first, up.filename("key").unwrap());
        up.generation = "invalid/name".into();
        assert!(up.filename("key").is_err());
    }

    #[test]
    fn in_flight_upload_survives_expiry_and_rejects_replacement() {
        let mut up = fixture();
        assert!(up.active(9));
        let held = Chunk {
            file: up.checked_file(false, None).unwrap().clone(),
            remaining: 12,
            refresh: None,
        };
        assert!(up.active(10));
        assert_eq!(up.checked_file(false, None).unwrap_err().0, Code::CONFLICT);
        assert!(up.checked_file(false, Some(&held)).is_ok());
        up.file = Some(Arc::new(tempfile::tempfile().unwrap()));
        assert_eq!(
            up.checked_file(false, Some(&held)).unwrap_err().0,
            Code::CONFLICT
        );
        assert!(!up.active(10));
        assert!(up.checked_file(false, None).is_ok());
    }
}
