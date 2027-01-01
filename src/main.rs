mod accounts;
mod admin;
mod archive;
mod audit;
mod auth;
mod events;
mod files;
mod media;
mod runtime;
mod shares;
mod store;
mod subtitles;
mod tus;

use anyhow::{Context, ensure};
use axum::{
    Json, Router,
    body::Bytes,
    extract::{Path as Route, Query, State},
    http::{HeaderMap, Method, StatusCode as Code},
    response::{Html, IntoResponse, Response},
    routing::{any, get},
};
use clap::{Parser, Subcommand};
use serde_json::{Value, json};
use std::{
    collections::HashMap,
    fs::{self, File},
    io,
    net::SocketAddr,
    path::{Path, PathBuf},
    sync::Arc,
};
use store::{Database, User, clean, random, within};
use tower_http::services::ServeDir;

#[derive(Parser)]
#[command(version = backend_version())]
struct Cli {
    #[arg(long, short = 'd', global = true)]
    database: Option<PathBuf>,
    #[arg(long, short = 'c', global = true)]
    config: Option<PathBuf>,
    #[command(subcommand)]
    command: Command,
}

#[derive(Subcommand)]
enum Command {
    /// Create a new database with a generated administrator password.
    Init,
    /// Read a stopped Go deployment's BoltDB backup into a new database.
    Migrate { source: PathBuf },
    /// Serve a previously initialized or migrated database.
    Serve(Box<runtime::Options>),
    #[command(flatten)]
    Admin(admin::Admin),
}

#[derive(Clone, Default, serde::Serialize, serde::Deserialize)]
struct Session {
    jti: String,
    previous: String,
    rotated: i64,
    issued: i64,
    #[serde(default)]
    profile_updated: bool,
    id: u64,
    team: u64,
    sid: String,
    expires: i64,
}
impl Session {
    fn needs_renewal(&self) -> bool {
        self.profile_updated || self.expires - now() < 3600
    }
}
struct App {
    db: Database,
    path: PathBuf,
    root: PathBuf,
    template: String,
    base_url: String,
    runtime: runtime::Runtime,
    uploads: HashMap<String, tus::Upload>,
}
type Shared = Arc<tokio::sync::RwLock<App>>;

#[derive(Debug)]
struct Error(Code);
type Result<T> = std::result::Result<T, Error>;
const DENIED: Error = Error(Code::FORBIDDEN);
const BAD: Error = Error(Code::BAD_REQUEST);
const MISSING: Error = Error(Code::NOT_FOUND);
const LOGIN: Error = Error(Code::UNAUTHORIZED);
const CONFLICT: Error = Error(Code::CONFLICT);
const SERVER: Error = Error(Code::INTERNAL_SERVER_ERROR);
impl IntoResponse for Error {
    fn into_response(self) -> Response {
        (self.0, format!("{}\n", self.0)).into_response()
    }
}
impl From<io::Error> for Error {
    fn from(e: io::Error) -> Self {
        match e.kind() {
            io::ErrorKind::NotFound => MISSING,
            io::ErrorKind::PermissionDenied => DENIED,
            io::ErrorKind::AlreadyExists => CONFLICT,
            io::ErrorKind::InvalidInput | io::ErrorKind::NotADirectory => BAD,
            _ => {
                eprintln!("I/O error: {e}");
                SERVER
            }
        }
    }
}

fn require(ok: bool) -> Result<()> {
    if ok { Ok(()) } else { Err(DENIED) }
}
fn now() -> i64 {
    chrono::Utc::now().timestamp()
}
fn decode(s: &str) -> Result<String> {
    percent_encoding::percent_decode_str(s)
        .decode_utf8()
        .map(|s| s.into_owned())
        .map_err(|_| BAD)
}
fn ok() -> Result<Response> {
    Ok("200 OK\n".into_response())
}
fn json_response(v: impl serde::Serialize) -> Result<Response> {
    Ok(Json(v).into_response())
}

struct Request {
    method: Method,
    route: String,
    tus_path: Option<String>,
    headers: HeaderMap,
    query: HashMap<String, String>,
    body: Bytes,
    staged: Option<(File, u64)>,
    chunk: Option<tus::Chunk>,
    cancel: tokio_util::sync::CancellationToken,
    search_slot: Option<Arc<tokio::sync::SemaphorePermit<'static>>>,
}
impl Request {
    fn check_connection(&self) -> Result<()> {
        if self.cancel.is_cancelled() {
            return Err(Error(Code::REQUEST_TIMEOUT));
        }
        Ok(())
    }
    fn len(&self) -> u64 {
        self.staged
            .as_ref()
            .map_or(self.body.len() as u64, |(_, size)| *size)
    }
    fn reader(&self) -> Box<dyn io::Read + '_> {
        match &self.staged {
            Some((file, _)) => Box::new(file),
            None => Box::new(&self.body[..]),
        }
    }
    async fn drain(mut body: axum::body::Body) {
        use http_body_util::BodyExt;
        let mut remaining = 32 << 20;
        while let Some(Ok(frame)) = body.frame().await {
            if let Some(data) = frame.data_ref() {
                if data.len() >= remaining {
                    break;
                }
                remaining -= data.len();
            }
        }
    }

    // Stage large requests before taking the write lock. The final handler
    // reloads the session and checks permissions again before committing.
    async fn receive(mut self, app: Shared, body: axum::body::Body) -> Result<Self> {
        let tus = self.route.starts_with("tus/") && self.method == Method::PATCH;
        if tus {
            let state = app.clone();
            let (req, chunk) = tokio::task::spawn_blocking(move || {
                let mut state = state.blocking_write();
                let _guard = state.refresh()?;
                let chunk = state.begin_chunk(&self);
                Ok::<_, Error>((self, chunk))
            })
            .await
            .map_err(|_| SERVER)??;
            let chunk = match chunk {
                Ok(c) => c,
                Err(err) => {
                    Self::drain(body).await;
                    return Err(err);
                }
            };
            // Renew the upload while receiving either a fixed-length or a
            // chunked request. No application or transaction lock is held.
            tokio::select! {
                result=req.read_body(app,body,Some(chunk.remaining))=>{
                    self=result?;
                    self.chunk=Some(chunk);
                    return Ok(self);
                }
                err=chunk.maintain()=>return Err(err),
            }
        }
        self.read_body(app, body, None).await
    }

    async fn read_body(
        mut self,
        app: Shared,
        mut body: axum::body::Body,
        remaining: Option<u64>,
    ) -> Result<Self> {
        use http_body_util::BodyExt;
        use tokio::io::{AsyncSeekExt, AsyncWriteExt};
        let resource = self.route.starts_with("resources/")
            && matches!(self.method, Method::POST | Method::PUT);
        let tus = remaining.is_some();
        let length = self.header("content-length").parse::<usize>().ok();
        if (!resource && !tus) || length.is_some_and(|v| v <= 2 << 20) {
            self.body = axum::body::to_bytes(body, if resource || tus { 2 << 20 } else { 1 << 20 })
                .await
                .map_err(|_| Error(Code::PAYLOAD_TOO_LARGE))?;
            return Ok(self);
        }
        let (mut request, file) = if tus {
            (self, tempfile::tempfile()?)
        } else {
            tokio::task::spawn_blocking(move || {
                let mut state = app.blocking_write();
                let _guard = state.refresh()?;
                let s = state.session(&self)?;
                let u = state.effective(s.id, s.team)?;
                let tree = files::Tree::new(&state, &u, "/")?;
                let path = self.route.split_once('/').ok_or(BAD)?.1;
                require(!path.is_empty())?;
                let temp = if self.method == Method::PUT {
                    require(u.perm.modify)?;
                    tree.path(path)?.metadata()?;
                    tempfile::tempfile()?
                } else {
                    let dest = tree.upload_target(path, self.param("override") == "true")?;
                    let parent = dest.parent().ok_or(BAD)?;
                    if parent.is_dir() {
                        tempfile::tempfile_in(parent)?
                    } else {
                        tempfile::tempfile()?
                    }
                };
                Ok::<_, Error>((self, temp))
            })
            .await
            .map_err(|_| SERVER)??
        };
        // Batch network frames before handing work to the filesystem pool.
        let mut temp =
            tokio::io::BufWriter::with_capacity(256 << 10, tokio::fs::File::from_std(file));
        let mut size = 0u64;
        let limit = remaining.unwrap_or(u64::MAX);
        while let Some(frame) = body.frame().await {
            if let Ok(data) = frame.map_err(|_| BAD)?.into_data() {
                if data.len() as u64 > limit - size {
                    Self::drain(body).await;
                    return Err(Error(Code::PAYLOAD_TOO_LARGE));
                }
                temp.write_all(&data).await?;
                size += data.len() as u64;
            }
        }
        temp.flush().await?;
        let mut temp = temp.into_inner();
        temp.rewind().await?;
        request.staged = Some((temp.into_std().await, size));
        Ok(request)
    }
    fn header(&self, name: &str) -> &str {
        self.headers
            .get(name)
            .and_then(|v| v.to_str().ok())
            .unwrap_or("")
    }
    fn not_modified(&self, etag: &str) -> bool {
        self.header("if-none-match").split(',').any(|candidate| {
            let item = candidate.trim();
            item == "*" || item.strip_prefix("W/").unwrap_or(item) == etag
        })
    }
    fn param(&self, name: &str) -> &str {
        self.query.get(name).map_or("", String::as_str)
    }
    fn json(&self) -> Result<Value> {
        if self.body.len() > 1 << 20 {
            return Err(Error(Code::PAYLOAD_TOO_LARGE));
        }
        serde_json::from_slice(&self.body).map_err(|_| BAD)
    }
    fn token(&self) -> &str {
        let auth = self.header("x-auth");
        if auth.is_empty() && (self.method == Method::GET || self.method == Method::HEAD) {
            return self
                .header("cookie")
                .split(';')
                .find_map(|s| s.trim().strip_prefix("auth="))
                .unwrap_or("");
        }
        auth
    }
}

impl App {
    fn refresh(&mut self) -> Result<Option<File>> {
        if let Some(cache) = &self.runtime.redis {
            let guard = cache.guard()?;
            self.db = runtime::load(&self.path).map_err(|_| SERVER)?;
            return Ok(Some(guard));
        }
        Ok(None)
    }
    fn commit(&mut self, mut db: Database) -> Result<()> {
        db.validate().map_err(|_| BAD)?;
        db.save(&self.path, false).map_err(|err| {
            eprintln!("save: {err}");
            SERVER
        })?;
        self.db = db;
        Ok(())
    }
    fn read(
        &self,
        r: &Request,
        area: &str,
        tail: &str,
        actor: Option<&Session>,
    ) -> Result<Response> {
        if area == "public" {
            return self.public(r, tail);
        }
        let session = actor.ok_or(LOGIN)?;
        let user = self.effective(session.id, session.team)?;
        let path = clean(tail).map_err(|_| BAD)?;
        let mut response = self.read_files(r, &user, area, &path)?;
        if session.needs_renewal() {
            response
                .headers_mut()
                .insert("x-renew-token", "true".parse().unwrap());
        }
        Ok(response)
    }
    fn handle(&mut self, r: &Request, actor: Option<&Session>) -> Result<Response> {
        let (area, tail) = r.route.split_once('/').unwrap_or((&r.route, ""));
        if r.route == "login" && matches!(r.method, Method::POST | Method::GET) {
            return self.login(r);
        }
        if r.route == "signup" && matches!(r.method, Method::POST | Method::GET) {
            return self.signup(r);
        }
        let session = actor.ok_or(LOGIN)?;
        // These operations must still work when the current team directory is unavailable.
        let user = if area == "logout"
            || (area == "teams" && (tail == "mine" || tail.ends_with("/switch")))
        {
            self.db
                .users
                .iter()
                .find(|u| u.id == session.id)
                .cloned()
                .ok_or(LOGIN)?
        } else {
            self.effective(session.id, session.team)?
        };
        let path = clean(tail).map_err(|_| BAD)?;
        let result = match area {
            "users" | "teams" | "logout" | "renew" | "settings" => self.account(r, session, &user),
            "share" | "shares" => self.shares(r, session, &user, &path),
            "tus" => self.tus(r, session, &user, &path),
            "resources" => self.write_files(r, &user, &path),
            _ => Err(MISSING),
        };
        let mut response = result?;
        if !self.db.sessions.contains_key(&session.sid)
            && area != "renew"
            && !tail.ends_with("/switch")
        {
            response
                .headers_mut()
                .insert("x-session-revoked", "true".parse().unwrap());
            response
                .headers_mut()
                .insert("x-renew-token", "false".parse().unwrap());
        } else if area != "renew" && !tail.ends_with("/switch") && session.needs_renewal() {
            response
                .headers_mut()
                .insert("x-renew-token", "true".parse().unwrap());
        }
        Ok(response)
    }
}

async fn api(
    State(app): State<Shared>,
    peer: Option<axum::Extension<axum::extract::ConnectInfo<SocketAddr>>>,
    Route(route): Route<String>,
    Query(query): Query<HashMap<String, String>>,
    request: axum::extract::Request,
) -> Response {
    let (parts, body) = request.into_parts();
    let method = parts.method;
    let headers = parts.headers;
    // Unmatched GET routes in the Go mux fall back to the Vue entry page.
    let (area, tail) = route.split_once('/').unwrap_or((&route, ""));
    if method == Method::HEAD && area != "tus" {
        return Code::NOT_FOUND.into_response();
    }
    if method == Method::GET {
        let known = match area {
            "users" => route == "users" || tail.parse::<u64>().is_ok(),
            "teams" => route == "teams" || tail == "mine",
            "login" | "signup" | "renew" | "settings" | "shares" => route == area,
            "public" => tail.starts_with("dl/") || tail.starts_with("share/"),
            "share" | "resources" | "usage" | "raw" | "search" | "subtitle" | "preview" | "tus" => {
                true
            }
            _ => false,
        };
        if !known {
            let mut page = index(State(app)).await.into_response();
            page.headers_mut().insert(
                "cache-control",
                "no-cache, no-store, must-revalidate".parse().unwrap(),
            );
            return page;
        }
    }
    // A slow upload must not consume the permits used for downloads,
    // upload status, or session management. Keep both queues bounded in flight.
    static UPLOADS: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(16);
    static API: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(8);
    let pool = match (area, &method) {
        ("tus", &Method::PATCH) | ("resources", &Method::POST | &Method::PUT) => &UPLOADS,
        _ => &API,
    };
    let Ok(_permit) = pool.acquire().await else {
        return SERVER.into_response();
    };
    let tus_head = area == "tus" && matches!(method, Method::GET | Method::HEAD);
    let tus_path = if area == "tus" && method == Method::POST {
        parts.uri.path().strip_prefix("/api/tus").map(str::to_owned)
    } else {
        None
    };
    let req = Request {
        tus_path,
        method,
        headers,
        route,
        query,
        body: Bytes::new(),
        staged: None,
        chunk: None,
        cancel: Default::default(),
        search_slot: None,
    };
    let mut request = match req.receive(app.clone(), body).await {
        Ok(req) => req,
        Err(err) => return err.into_response(),
    };
    // Queue before acquiring application locks or opening a directory. The
    // producer retains the permit until its stream finishes or disconnects.
    if request.method == Method::GET && request.route.split('/').next() == Some("search") {
        static SEARCH: tokio::sync::Semaphore = tokio::sync::Semaphore::const_new(8);
        let Ok(slot) = SEARCH.acquire().await else {
            return SERVER.into_response();
        };
        request.search_slot = Some(Arc::new(slot));
    }
    // spawn_blocking tasks outlive the HTTP future unless they observe cancellation.
    let _cancel_on_disconnect = request.cancel.clone().drop_guard();
    let mut response = tokio::task::spawn_blocking(move || {
        let _permit = _permit;
        let (area, tail) = request
            .route
            .split_once('/')
            .unwrap_or((&request.route, ""));
        let peer = peer.map(|p| p.0.0.ip().to_string()).unwrap_or_default();
        let read = matches!(request.method, Method::GET | Method::HEAD)
            && matches!(
                area,
                "public" | "resources" | "raw" | "preview" | "subtitle" | "search" | "usage"
            );
        if read {
            let state = app.blocking_read();
            if state.runtime.redis.is_none() {
                let actor = state.session(&request).ok();
                let result = state.read(&request, area, tail, actor.as_ref());
                audit::record(&state, &request, &peer, actor.as_ref(), &result);
                return result;
            }
        }
        let mut state = app.blocking_write();
        let _guard = state.refresh()?;
        let actor = state.session(&request).ok();
        let result = if read {
            state.read(&request, area, tail, actor.as_ref())
        } else {
            state.handle(&request, actor.as_ref())
        };
        let actor = if area == "login" && result.is_ok() {
            result
                .as_ref()
                .ok()
                .and_then(|v| v.extensions().get::<Session>())
        } else {
            actor.as_ref()
        };
        audit::record(&state, &request, &peer, actor, &result);
        result
    })
    .await
    .unwrap_or(Err(SERVER))
    .into_response();
    let headers = response.headers_mut();
    headers.insert("referrer-policy", "no-referrer".parse().unwrap());
    headers.insert("x-frame-options", "SAMEORIGIN".parse().unwrap());
    let cache = if tus_head
        || headers
            .get("content-type")
            .is_some_and(|v| v == "text/plain")
    {
        "no-store"
    } else if headers.contains_key("etag") {
        "private, no-cache"
    } else {
        "no-cache, no-store, must-revalidate"
    };
    headers.insert("cache-control", cache.parse().unwrap());
    headers.insert("x-content-type-options", "nosniff".parse().unwrap());
    headers.insert(
        "content-security-policy",
        "default-src 'none'; sandbox".parse().unwrap(),
    );
    response
}

async fn index(State(app): State<Shared>) -> Result<Html<String>> {
    let app = app.read().await;
    let s = &app.db.settings;
    let b = &s["branding"];
    let auth = &s["authMethod"];
    let captcha = &app.db.auther["recaptcha"];
    let enabled = auth == "json" && captcha["secret"].as_str().is_some_and(|s| !s.is_empty());
    let css = app
        .runtime
        .branding
        .as_ref()
        .is_some_and(|dir| dir.join("custom.css").is_file());
    let cfg = json!({"AuthMethod":auth,"BaseURL":app.base_url,"StaticURL":format!("{}/static",app.base_url),"Name":b["name"],
        "Theme":b["theme"],"Color":b["color"],"CSS":css,"DisableExternal":b["disableExternal"],
        "DisableUsedPercentage":b["disableUsedPercentage"],"LoginPage":auth!="proxy" && auth!="noauth","LogoutPage":s["logoutPage"].as_str().filter(|v|!v.is_empty()).unwrap_or("/login"),"NoAuth":auth=="noauth",
        "Signup":s["signup"],"HideLoginButton":s["hideLoginButton"],"ReCaptcha":enabled,"ReCaptchaKey":captcha["key"],"EnableExec":app.runtime.exec && s["teamIsolation"]!=true,
        "EnableThumbs":app.runtime.thumbs,"ResizePreview":app.runtime.resize,"Version":format!("Rust {}",backend_version()),
        "TusSettings":{"chunkSize":s["tus"]["chunkSize"].as_u64().unwrap_or(10485760),"retryCount":s["tus"]["retryCount"].as_u64().unwrap_or(5)}});
    let mut html = app.template.clone();
    let base_url = &app.base_url;
    let captcha_tag = if enabled {
        let host =
            reqwest::Url::parse(captcha["host"].as_str().ok_or(SERVER)?).map_err(|_| SERVER)?;
        format!(
            r#"<script src="{}/recaptcha/api.js?render=explicit"></script>"#,
            host.origin().ascii_serialization()
        )
    } else {
        String::new()
    };
    let css_tag = if css {
        format!(r#"<link rel="stylesheet" href="{base_url}/static/custom.css">"#)
    } else {
        String::new()
    };
    let escape = |v: &str| {
        v.replace('&', "&amp;")
            .replace('<', "&lt;")
            .replace('>', "&gt;")
            .replace('"', "&quot;")
            .replace('[', "&#91;")
    };
    let title = escape(
        b["name"]
            .as_str()
            .filter(|s| !s.is_empty())
            .unwrap_or("File Browser"),
    );
    let color = escape(
        b["color"]
            .as_str()
            .filter(|s| !s.is_empty())
            .unwrap_or("#2979ff"),
    );
    for (field, default) in [
        ("ReCaptcha", captcha_tag.as_str()),
        ("CSS", css_tag.as_str()),
        ("Name", title.as_str()),
        ("Color", color.as_str()),
    ] {
        let start = html
            .find(&format!("[{{[ if .{field} -]}}]"))
            .ok_or(SERVER)?;
        let end = start + html[start..].find("[{[ end ]}]").ok_or(SERVER)? + "[{[ end ]}]".len();
        html.replace_range(start..end, default);
    }
    Ok(Html(
        html.replace("[{[ .StaticURL ]}]", &format!("{base_url}/static"))
            .replace("[{[ .Json ]}]", &cfg.to_string().replace('<', "\\u003c")),
    ))
}

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    let mut args: Vec<_> = std::env::args_os().collect();
    // Go accepts server flags without a subcommand. Skip global database
    // option values when looking for a command.
    let mut index = 1;
    while let Some(word) = args.get(index).and_then(|s| s.to_str()) {
        if matches!(word, "-d" | "--database" | "-c" | "--config") {
            index += 2;
        } else if word.starts_with("--database=") || word.starts_with("--config=") {
            index += 1;
        } else {
            break;
        }
    }
    let implicit = args.get(index).is_none_or(|s| {
        s.to_str().is_some_and(|v| {
            v.starts_with('-') && !matches!(v, "-h" | "--help" | "-V" | "--version")
        })
    });
    if implicit {
        args.insert(1, "serve".into());
    }
    let cli = Cli::parse_from(args);
    let cfg = runtime::config(cli.config, implicit)?;
    let db_path = cli
        .database
        .or_else(|| std::env::var_os("FB_DATABASE").map(PathBuf::from))
        .or_else(|| cfg["database"].as_str().map(PathBuf::from));
    let path = std::env::current_dir()?.join(
        db_path
            .as_deref()
            .unwrap_or(Path::new("filebrowser-rs.json")),
    );
    match cli.command {
        Command::Init => {
            let password = random();
            Database::new(&password)?.save(&path, true)?;
            println!("admin password: {password}");
        }
        Command::Migrate { source } => {
            let mut db = Database::migrate(&source)?;
            db.save(&path, true)?;
            println!(
                "Migrated {} users, {} teams, {} shares",
                db.users.len(),
                db.teams.len(),
                db.shares.len()
            );
        }
        Command::Serve(options) => options.serve(path, implicit, cfg).await?,
        Command::Admin(command) => command.run(&path)?,
    }
    Ok(())
}

fn backend_version() -> &'static str {
    option_env!("HY_RELEASE_TAG").unwrap_or(env!("CARGO_PKG_VERSION"))
}
