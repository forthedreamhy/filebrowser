use super::*;
use std::time::Duration;

#[derive(clap::Args, Default)]
pub struct Options {
    #[arg(long, short = 'r')]
    root: Option<PathBuf>,
    #[arg(long)]
    listen: Option<SocketAddr>,
    #[arg(long, short = 'a')]
    address: Option<String>,
    #[arg(long, short = 'p')]
    port: Option<u16>,
    #[arg(long, short = 'l')]
    log: Option<String>,
    #[arg(long)]
    frontend: Option<PathBuf>,
    #[arg(long, short = 'b', aliases = ["baseURL","baseurl"])]
    base_url: Option<String>,
    #[arg(long, short = 't')]
    cert: Option<PathBuf>,
    #[arg(long, short = 'k')]
    key: Option<PathBuf>,
    #[arg(long)]
    socket: Option<PathBuf>,
    #[arg(long, alias = "socketPerm")]
    socket_perm: Option<String>,
    #[arg(long, short = 'u')]
    username: Option<String>,
    /// bcrypt hash for the first account during quick setup.
    #[arg(long)]
    password: Option<String>,
    #[arg(long)]
    noauth: bool,
    #[arg(long, alias = "tokenExpirationTime")]
    token_expiration_time: Option<String>,
    #[arg(long, alias = "cacheDir")]
    cache_dir: Option<PathBuf>,
    #[arg(long, alias = "cacheMaxAge")]
    cache_max_age: Option<String>,
    #[arg(long, alias = "cacheMaxSizeMB")]
    cache_max_size_mb: Option<u64>,
    #[arg(long, aliases = ["imageProcessors","img-processors"])]
    image_processors: Option<usize>,
    #[arg(long, alias = "redisCacheUrl")]
    redis_cache_url: Option<String>,
    #[arg(long)]
    enable_exec: bool,
    /// Follow links outside the user scope. Only enable for trusted file trees.
    #[arg(long,alias="followExternalSymlinks",num_args=0..=1,default_missing_value="true")]
    follow_external_symlinks: Option<bool>,
    #[arg(long="disableExec",alias="disable-exec",num_args=0..=1,default_missing_value="true")]
    disable_exec: Option<bool>,
    #[arg(long,alias="disableThumbnails",num_args=0..=1,default_missing_value="true")]
    disable_thumbnails: Option<bool>,
    #[arg(long,alias="disablePreviewResize",num_args=0..=1,default_missing_value="true")]
    disable_preview_resize: Option<bool>,
    #[arg(long,alias="disableTypeDetectionByHeader",num_args=0..=1,default_missing_value="true")]
    disable_type_detection_by_header: Option<bool>,
    #[arg(long,alias="disableImageResolutionCalc",num_args=0..=1,default_missing_value="true")]
    disable_image_resolution_calc: Option<bool>,
}

pub struct Runtime {
    pub ttl: i64,
    pub exec: bool,
    pub external_links: bool,
    pub reserved: Arc<Vec<PathBuf>>,
    pub thumbs: bool,
    pub resize: bool,
    pub sniff: bool,
    pub cache: Option<media::Cache>,
    pub processors: tokio::sync::Semaphore,
    pub redis: Option<tus::SharedCache>,
    pub log: Option<File>,
    pub stdout: bool,
    pub branding: Option<PathBuf>,
}

pub fn lock(path: &Path, shared: bool) -> anyhow::Result<File> {
    ensure!(!path.is_symlink(), "database cannot be a symlink");
    let file = File::options()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .open(path.with_added_extension("lock"))?;
    if shared {
        file.try_lock_shared()
    } else {
        file.try_lock()
    }
    .context("database already in use")?;
    Ok(file)
}

pub fn load(path: &Path) -> anyhow::Result<Database> {
    let mut db: Database = serde_json::from_reader(File::open(path)?)?;
    db.validate()?;
    Ok(db)
}

fn seconds(raw: &str) -> anyhow::Result<u64> {
    let seconds = humantime::parse_duration(raw)?.as_secs();
    ensure!(
        seconds > 0 && seconds <= i64::MAX as u64 / 2,
        "invalid duration"
    );
    Ok(seconds)
}

fn value(cfg: &Value, k: &str) -> Option<String> {
    match &cfg[k] {
        Value::String(s) if !s.is_empty() => Some(s.to_owned()),
        Value::Number(n) => Some(n.to_string()),
        _ => None,
    }
}

pub fn config(explicit: Option<PathBuf>, implicit: bool) -> anyhow::Result<Value> {
    let file = explicit
        .or_else(|| std::env::var_os("FB_CONFIG").map(PathBuf::from))
        .or_else(|| {
            if !implicit {
                return None;
            }
            let paths = [
                Some(PathBuf::from(".")),
                std::env::var_os("HOME").map(PathBuf::from),
                Some(PathBuf::from("/etc/filebrowser")),
            ];
            paths
                .into_iter()
                .flatten()
                .flat_map(|dir| {
                    ["json", "toml", "yaml", "yml"]
                        .into_iter()
                        .map(move |ext| dir.join(format!(".filebrowser.{ext}")))
                })
                .find(|p| p.is_file())
        });
    match file {
        Some(path) => admin::read(&path),
        None => Ok(json!({})),
    }
}

impl Options {
    pub async fn serve(self, path: PathBuf, implicit: bool, mut cfg: Value) -> anyhow::Result<()> {
        use heck::ToShoutySnakeCase;
        ensure!(cfg.is_object(), "expected an object in server config");
        for k in [
            "redisCacheUrl",
            "root",
            "address",
            "port",
            "baseURL",
            "log",
            "socket",
            "socketPerm",
            "cert",
            "key",
            "tokenExpirationTime",
            "cacheDir",
            "cacheMaxAge",
            "cacheMaxSizeMB",
            "imageProcessors",
            "disableThumbnails",
            "disablePreviewResize",
            "disableTypeDetectionByHeader",
            "disableImageResolutionCalc",
            "disableExec",
            "followExternalSymlinks",
            "username",
            "password",
            "noauth",
        ] {
            if let Ok(v) = std::env::var(format!("FB_{}", k.to_shouty_snake_case()))
                .or_else(|_| std::env::var(format!("FB_{}", k.to_ascii_uppercase())))
            {
                cfg[k] = if k.starts_with("disable")
                    || matches!(k, "noauth" | "followExternalSymlinks")
                {
                    json!(v.parse::<bool>()?)
                } else {
                    json!(v)
                };
            }
        }
        let opt = |k: &str| value(&cfg, k);
        #[cfg(windows)]
        ensure!(
            self.socket.is_none()
                && opt("socket").is_none()
                && self.redis_cache_url.as_ref().is_none_or(|s| s.is_empty())
                && opt("redisCacheUrl").is_none_or(|s| s.is_empty()),
            "Unix sockets and shared Redis uploads require Linux or WSL"
        );
        let frontend = self
            .frontend
            .unwrap_or_else(|| {
                std::env::current_exe()
                    .ok()
                    .and_then(|p| p.parent().map(|dir| dir.join("frontend/dist")))
                    .filter(|p| p.is_dir())
                    .unwrap_or_else(|| PathBuf::from("frontend/dist"))
            })
            .canonicalize()
            .context("build frontend or specify --frontend")?;
        let explicit_root = self.root.or_else(|| opt("root").map(PathBuf::from));
        if implicit && !path.try_exists()? {
            let root = explicit_root
                .as_ref()
                .context("provide --root for quick setup")?
                .canonicalize()?;
            let parent = path
                .parent()
                .context("missing database directory")?
                .canonicalize()?;
            ensure!(
                root.is_dir()
                    && !parent.starts_with(&root)
                    && !parent.starts_with(&frontend)
                    && !frontend.starts_with(&root)
                    && !root.starts_with(&frontend),
                "separate data, frontend and database paths required"
            );
            let password = random();
            let mut new = Database::new(&password)?;
            new.server["root"] = json!(root);
            let hash = self.password.or_else(|| opt("password"));
            let noauth = self.noauth || cfg["noauth"] == true;
            if noauth {
                new.settings["authMethod"] = json!("noauth");
            }
            if let Some(name) = self.username.or_else(|| opt("username")) {
                new.users[0].username = name;
            }
            if let Some(v) = &hash {
                new.users[0].password = v.clone();
            }
            new.save(&path, true)?;
            if hash.is_none() && !noauth {
                println!("admin password: {password}");
            }
        }
        let redis_url = self
            .redis_cache_url
            .or_else(|| opt("redisCacheUrl"))
            .filter(|v| !v.is_empty());
        let _lock = lock(&path, redis_url.is_some())?;
        let mut db = load(&path)?;
        ensure!(
            !db.users.is_empty(),
            "create the first administrator with users add"
        );
        if serde_json::from_reader::<_, Value>(File::open(&path)?)?
            .get("signing_key")
            .is_none()
        {
            db.save(&path, false)?;
        }
        let setting = |k: &str| opt(k).or_else(|| value(&db.server, k));
        let root = explicit_root
            .or_else(|| setting("root").map(PathBuf::from))
            .context("provide --root")?
            .canonicalize()?;

        let private = |p: &Path| !p.starts_with(&root) && !p.starts_with(&frontend);
        ensure!(
            root.is_dir()
                && private(&path.canonicalize()?)
                && !frontend.starts_with(&root)
                && !root.starts_with(&frontend),
            "separate data, frontend and database paths required"
        );
        let base_url = self
            .base_url
            .or_else(|| setting("baseURL"))
            .unwrap_or_default()
            .trim_end_matches('/')
            .to_owned();
        ensure!(
            base_url.is_empty()
                || (base_url.starts_with('/')
                    && clean(&base_url)? == base_url
                    && base_url
                        .bytes()
                        .all(|b| b.is_ascii_alphanumeric() || b"/_-.".contains(&b))),
            "invalid URL prefix"
        );
        let ttl = seconds(
            &self
                .token_expiration_time
                .or_else(|| setting("tokenExpirationTime"))
                .unwrap_or_else(|| "2h".into()),
        )? as i64;
        let socket = self.socket.or_else(|| setting("socket").map(PathBuf::from));
        let socket_perm = self
            .socket_perm
            .or_else(|| setting("socketPerm"))
            .map(|v| {
                if v.starts_with('0') {
                    u32::from_str_radix(v.trim_start_matches("0o"), 8)
                } else {
                    v.parse()
                }
            })
            .transpose()?
            .unwrap_or(0o660);
        ensure!(socket_perm <= 0o777, "invalid socket permissions");
        let cert = self.cert.or_else(|| {
            opt("cert")
                .or_else(|| setting("tlsCert"))
                .map(PathBuf::from)
        });
        let key = self
            .key
            .or_else(|| opt("key").or_else(|| setting("tlsKey")).map(PathBuf::from));
        ensure!(
            cert.is_some() == key.is_some(),
            "both --cert and --key are required"
        );
        ensure!(
            socket.is_none()
                || (self.address.is_none()
                    && self.port.is_none()
                    && self.listen.is_none()
                    && key.is_none()),
            "socket conflicts with TCP/TLS options"
        );
        let addr = self
            .address
            .or_else(|| setting("address"))
            .unwrap_or_else(|| "127.0.0.1".into());
        let port = self
            .port
            .or(setting("port").map(|p| p.parse()).transpose()?)
            .unwrap_or(8080);
        let listen = match self.listen {
            Some(v) => v,
            None => tokio::net::lookup_host((addr.as_str(), port))
                .await?
                .next()
                .context("invalid address")?,
        };
        let branding = value(&db.settings["branding"], "files")
            .map(PathBuf::from)
            .filter(|p| p.is_dir())
            .map(fs::canonicalize)
            .transpose()?;
        if let Some(dir) = &branding {
            ensure!(
                private(dir) && !root.starts_with(dir) && !path.canonicalize()?.starts_with(dir),
                "branding must be separate from private data"
            );
        }
        let destination = self.log.or_else(|| setting("log"));
        let log = match destination.as_deref() {
            None | Some("stdout" | "stderr" | "") => None,
            Some(dest) => {
                let file = File::options().create(true).append(true).open(dest)?;
                ensure!(
                    private(&Path::new(dest).canonicalize()?),
                    "invalid log directory"
                );
                Some(file)
            }
        };
        let processors = self
            .image_processors
            .or(opt("imageProcessors").map(|v| v.parse()).transpose()?)
            .unwrap_or(4);
        ensure!(
            (1..=256).contains(&processors),
            "invalid image processor count"
        );
        let cache = if let Some(dir) = self
            .cache_dir
            .or_else(|| opt("cacheDir").map(PathBuf::from))
        {
            fs::create_dir_all(&dir)?;
            let dir = dir.canonicalize()?;
            ensure!(
                private(&dir),
                "cache must be outside frontend and served files"
            );
            let size = self
                .cache_max_size_mb
                .or(opt("cacheMaxSizeMB").map(|v| v.parse()).transpose()?)
                .unwrap_or(1024);
            let age = seconds(
                &self
                    .cache_max_age
                    .or_else(|| opt("cacheMaxAge"))
                    .unwrap_or_else(|| "720h".into()),
            )?;
            Some(media::Cache::new(dir, size, Duration::from_secs(age))?)
        } else {
            None
        };
        let redis = redis_url
            .map(|url| tus::SharedCache::connect(&url, &path))
            .transpose()?;
        let enabled = |feature: &str, disable: &str| {
            cfg[disable]
                .as_bool()
                .map(|v| !v)
                .unwrap_or(db.server[feature] != false)
        };
        let database = path.canonicalize()?;
        let mut reserved = vec![frontend.clone(), database.clone()];
        for ext in ["lock", "transaction", "uploads"] {
            reserved.push(database.with_added_extension(ext));
        }
        if let Some(key) = &key {
            reserved.push(key.canonicalize()?);
        }
        if let Some(dest) = destination.as_ref().filter(|_| log.is_some()) {
            reserved.push(Path::new(dest).canonicalize()?);
        }
        let runtime = Runtime {
            reserved: Arc::new(reserved),
            external_links: self
                .follow_external_symlinks
                .or_else(|| cfg["followExternalSymlinks"].as_bool())
                .unwrap_or(db.server["followExternalSymlinks"] == true),
            ttl,
            log,
            stdout: destination.as_deref() == Some("stdout"),
            branding: branding.clone(),
            cache,
            redis,
            processors: tokio::sync::Semaphore::new(processors),
            exec: self.disable_exec.map(|v| !v).unwrap_or_else(|| {
                self.enable_exec
                    || cfg["disableExec"]
                        .as_bool()
                        .map(|v| !v)
                        .unwrap_or(db.server["enableExec"] == true)
            }),
            thumbs: self
                .disable_thumbnails
                .map_or_else(|| enabled("enableThumbnails", "disableThumbnails"), |v| !v),
            resize: self
                .disable_preview_resize
                .map_or_else(|| enabled("resizePreview", "disablePreviewResize"), |v| !v),
            sniff: self.disable_type_detection_by_header.map_or_else(
                || enabled("typeDetectionByHeader", "disableTypeDetectionByHeader"),
                |v| !v,
            ),
        };
        let mut static_dir = ServeDir::new(&frontend)
            .precompressed_gzip()
            .precompressed_br();
        static_dir = static_dir.append_index_html_on_directories(false);
        let mut routes = Router::new()
            .route("/health", get(|| async { Json(json!({"status":"OK"})) }))
            .route("/api/command", get(events::websocket))
            .route("/api/command/", get(events::websocket))
            .route("/api/command/{*dir}", get(events::websocket))
            .route("/api/{*route}", any(api));
        if let Some(dir) = branding {
            routes = routes
                .route_service(
                    "/static/custom.css",
                    tower_http::services::ServeFile::new(dir.join("custom.css")),
                )
                .nest_service(
                    "/static/img",
                    ServeDir::new(dir.join("img")).fallback(ServeDir::new(frontend.join("img"))),
                );
        }
        let app = App {
            db,
            path,
            root: root.clone(),
            template: fs::read_to_string(frontend.join("public/index.html"))
                .context("build frontend first")?,
            base_url: base_url.clone(),
            uploads: HashMap::new(),
            runtime,
        };
        let state = Arc::new(tokio::sync::RwLock::new(app));
        let cleanup = Arc::downgrade(&state);
        tokio::spawn(async move {
            loop {
                tokio::time::sleep(Duration::from_secs(60)).await;
                let Some(app) = cleanup.upgrade() else { break };
                let _ = tokio::task::spawn_blocking(move || {
                    let mut app = app.blocking_write();
                    let time = now();
                    app.uploads.retain(|_, up| up.active(time));
                    if let Some(c) = &app.runtime.redis {
                        let _ = c.prune();
                    }
                })
                .await;
            }
        });
        let routes = routes
            .nest_service("/static", static_dir)
            .fallback(get(index))
            .with_state(state);
        let routes = if base_url.is_empty() {
            routes
        } else {
            Router::new().nest(&base_url, routes)
        };
        let routes = routes.layer(axum::middleware::from_fn(
            move |req: axum::extract::Request, next: axum::middleware::Next| {
                let base_url = base_url.clone();
                async move {
                    let path = req
                        .uri()
                        .path()
                        .strip_prefix(&base_url)
                        .unwrap_or(req.uri().path());
                    if path.is_empty() || path == "/static/" && !base_url.is_empty() {
                        let location = if path.is_empty() {
                            format!("{base_url}/")
                        } else {
                            "/static/".to_owned()
                        };
                        return (Code::MOVED_PERMANENTLY, [("location", location)]).into_response();
                    }
                    if path == "/static" {
                        return Code::NOT_FOUND.into_response();
                    }
                    let asset = path.starts_with("/static/");
                    let script = asset && path.ends_with(".js");
                    let worker = script && path.starts_with("/static/assets/archive.worker-");
                    let page = !asset && !path.starts_with("/api/") && path != "/health";
                    let mut res = next.run(req).await;
                    let cache = if asset && res.status().is_success() {
                        if script {
                            res.headers_mut().insert(
                                "content-type",
                                "application/javascript; charset=utf-8".parse().unwrap(),
                            );
                        }
                        if worker {
                            res.headers_mut().insert(
                                "content-security-policy",
                                "default-src 'self'; script-src 'self' 'wasm-unsafe-eval';"
                                    .parse()
                                    .unwrap(),
                            );
                        }
                        "public, max-age=86400"
                    } else if page {
                        "no-cache, no-store, must-revalidate"
                    } else {
                        return res;
                    };
                    res.headers_mut()
                        .insert("cache-control", cache.parse().unwrap());
                    res
                }
            },
        ));
        if let Some(socket) = socket {
            #[cfg(not(unix))]
            anyhow::bail!("Unix sockets unavailable: {}", socket.display());
            #[cfg(unix)]
            {
                let listener = tokio::net::UnixListener::bind(&socket)?;
                use std::os::unix::fs::PermissionsExt;
                fs::set_permissions(&socket, fs::Permissions::from_mode(socket_perm))?;
                eprintln!("Listening on {}", socket.display());
                axum::serve(listener, routes)
                    .with_graceful_shutdown(shutdown())
                    .await?;
                fs::remove_file(socket)?;
            }
        } else {
            let listener = tokio::net::TcpListener::bind(listen).await?;
            let addr = listener.local_addr()?;
            let service = routes.into_make_service_with_connect_info::<SocketAddr>();
            if let (Some(cert), Some(key)) = (cert, key) {
                ensure!(
                    private(&key.canonicalize()?),
                    "TLS key must be outside served directories"
                );
                let config =
                    axum_server::tls_rustls::RustlsConfig::from_pem_file(cert, key).await?;
                let handle = axum_server::Handle::new();
                let shutdown_handle = handle.clone();
                tokio::spawn(async move {
                    shutdown().await;
                    shutdown_handle.graceful_shutdown(Some(Duration::from_secs(15)));
                });
                eprintln!("Listening on https://{addr}");
                axum_server::from_tcp_rustls(listener.into_std()?, config)?
                    .handle(handle)
                    .serve(service)
                    .await?;
            } else {
                eprintln!("Listening on http://{addr}");
                axum::serve(listener, service)
                    .with_graceful_shutdown(shutdown())
                    .await?;
            }
        }
        Ok(())
    }
}
#[cfg(not(unix))]
async fn shutdown() {
    let _ = tokio::signal::ctrl_c().await;
}
#[cfg(unix)]
async fn shutdown() {
    let mut term =
        tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate()).expect("SIGTERM");
    tokio::select! {_=tokio::signal::ctrl_c()=>(),_=term.recv()=>()}
}
