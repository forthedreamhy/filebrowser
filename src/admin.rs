// Offline administration uses the same database lock and validation as serve.
use super::*;
use anyhow::{Result, bail};
use clap::CommandFactory;
use std::io::Write;

#[derive(Subcommand)]
pub enum Admin {
    Version,
    #[command(hide = true)]
    Docs {
        #[arg(long, default_value = "docs/cli")]
        out: PathBuf,
    },
    /// Write a shell completion script to standard output.
    #[command(subcommand)]
    Completion(Completion),
    Hash {
        password: String,
    },
    #[command(subcommand)]
    Config(Config),
    #[command(subcommand)]
    Users(Users),
    Rules {
        #[arg(long, short, global = true, conflicts_with = "id")]
        username: Option<String>,
        #[arg(long, short, global = true)]
        id: Option<u64>,
        #[command(subcommand)]
        action: Rules,
    },
    #[command(subcommand)]
    Cmds(Commands),
}

#[derive(Subcommand)]
pub enum Completion {
    Bash,
    Fish,
    #[command(name = "powershell")]
    PowerShell,
    Zsh,
}

impl Completion {
    fn write(&self) {
        use clap_complete::Shell;
        let shell = match self {
            Self::Bash => Shell::Bash,
            Self::Fish => Shell::Fish,
            Self::PowerShell => Shell::PowerShell,
            Self::Zsh => Shell::Zsh,
        };
        clap_complete::generate(
            shell,
            &mut Cli::command(),
            "filebrowser-hy",
            &mut std::io::stdout(),
        );
    }
}

fn docs(out: &Path) -> Result<()> {
    fn page(cmd: &clap::Command, out: &Path, name: &str) -> Result<()> {
        let mut doc = tempfile::NamedTempFile::new_in(out)?;
        let usage = cmd
            .clone()
            .render_long_help()
            .to_string()
            .lines()
            .map(str::trim_end)
            .collect::<Vec<_>>()
            .join("\n");
        writeln!(
            doc,
            "# {}\n\n```text\n{usage}\n```",
            name.replacen("filebrowser", "filebrowser-hy", 1)
        )?;
        let children = cmd
            .get_subcommands()
            .filter(|sub| !sub.is_hide_set() && sub.get_name() != "help");
        for (i, child) in children.enumerate() {
            if i == 0 {
                writeln!(doc, "\n## See Also\n")?;
            }
            let full = format!("{name} {}", child.get_name());
            writeln!(
                doc,
                "- [{}]({}.md)",
                full.replacen("filebrowser", "filebrowser-hy", 1),
                full.replace(' ', "-")
            )?;
            page(child, out, &full)?;
        }
        let path = out.join(format!("{}.md", name.replace(' ', "-")));
        doc.persist(&path)?;
        println!("- {}", path.display());
        Ok(())
    }
    fs::create_dir_all(out)?;
    let mut command = Cli::command()
        .name("filebrowser-hy")
        .bin_name("filebrowser-hy");
    command.build();
    page(&command, out, "filebrowser")
}

#[derive(Subcommand)]
pub enum Config {
    Init(Options),
    Set(Options),
    Cat,
    Export { file: PathBuf },
    Import { file: PathBuf },
}
#[derive(clap::Args)]
pub struct Options {
    /// Dotted Go-style options, e.g. --auth.method proxy --auth.header X-User
    #[arg(allow_hyphen_values = true, trailing_var_arg = true)]
    flags: Vec<String>,
}

#[derive(Subcommand)]
pub enum Users {
    Ls,
    Find {
        user: String,
    },
    Add {
        username: String,
        password: String,
        #[command(flatten)]
        options: Options,
    },
    Update {
        user: String,
        #[command(flatten)]
        options: Options,
    },
    Rm {
        user: String,
    },
    Export {
        file: PathBuf,
    },
    Import {
        file: PathBuf,
        #[arg(long)]
        overwrite: bool,
        #[arg(long)]
        replace: bool,
    },
}
#[derive(Subcommand)]
pub enum Rules {
    Ls,
    Add {
        path: String,
        #[arg(long, short)]
        allow: bool,
        #[arg(long, short)]
        regex: bool,
    },
    Rm {
        #[arg(long = "index")]
        flag_index: Option<usize>,
        index: usize,
        end: Option<usize>,
    },
}
#[derive(Subcommand)]
pub enum Commands {
    Ls,
    Add {
        event: String,
        #[arg(required = true, trailing_var_arg = true)]
        command: Vec<String>,
    },
    Rm {
        event: String,
        index: usize,
        end: Option<usize>,
    },
}

pub fn read(file: &Path) -> Result<Value> {
    let input = File::open(file)?;
    Ok(match file.extension().and_then(|x| x.to_str()) {
        Some("yml" | "yaml") => serde_yaml::from_reader(input)?,
        Some("toml") => toml::from_str(&fs::read_to_string(file)?)?,
        _ => serde_json::from_reader(input)?,
    })
}
// yaml.v3 uses lower-case Go field names. JSON uses the struct tags.
// Keep unknown map keys (notably event names) unchanged.
fn yaml_fields(value: &mut Value, writing: bool) -> Result<()> {
    const FIELDS: &[&str] = &[
        "hideLoginButton",
        "createUserDir",
        "teamIsolation",
        "userHomeBasePath",
        "viewMode",
        "singleClick",
        "redirectAfterCopyMove",
        "hideDotfiles",
        "dateFormat",
        "aceEditorTheme",
        "lockPassword",
        "authMethod",
        "logoutPage",
        "disableExternal",
        "disableUsedPercentage",
        "chunkSize",
        "retryCount",
        "minimumPasswordLength",
        "fileMode",
        "dirMode",
        "baseURL",
        "tlsKey",
        "tlsCert",
        "enableThumbnails",
        "resizePreview",
        "enableExec",
        "typeDetectionByHeader",
        "imageResolutionCalculation",
        "authHook",
        "tokenExpirationTime",
        "followExternalSymlinks",
    ];
    match value {
        Value::Object(map) => {
            for &field in FIELDS {
                let key = if field == "imageResolutionCalculation" {
                    "imageresolutioncal".into()
                } else {
                    field.to_ascii_lowercase()
                };
                let (from, to) = if writing {
                    (field, key.as_str())
                } else {
                    (key.as_str(), field)
                };
                if let Some(item) = map.remove(from) {
                    ensure!(
                        map.insert(to.into(), item).is_none(),
                        "duplicate YAML field {field}"
                    );
                }
            }
            for child in map.values_mut() {
                yaml_fields(child, writing)?;
            }
        }
        Value::Array(items) => {
            for item in items {
                yaml_fields(item, writing)?;
            }
        }
        _ => (),
    }
    Ok(())
}

fn import(file: &Path) -> Result<Value> {
    let mut value = read(file)?;
    match file.extension().and_then(|e| e.to_str()) {
        Some("yaml" | "yml") => {
            yaml_fields(&mut value, false)?;
            if let Some(server) = value.get_mut("server").and_then(Value::as_object_mut) {
                server.remove("caseinsensitivefs");
            }
        }
        Some("json") => (),
        _ => bail!("expected .json, .yaml or .yml"),
    }
    Ok(value)
}

fn export(file: &Path, value: &Value) -> Result<()> {
    let mut tmp = tempfile::NamedTempFile::new_in(file.parent().context("invalid path")?)?;
    match file.extension().and_then(|x| x.to_str()) {
        Some("yml" | "yaml") => {
            let mut copy = value.clone();
            yaml_fields(&mut copy, true)?;
            serde_yaml::to_writer(&mut tmp, &copy)?;
        }
        Some("json") => serde_json::to_writer_pretty(&mut tmp, value)?,
        _ => bail!("expected .json, .yaml or .yml"),
    }
    tmp.flush()?;
    tmp.persist_noclobber(file)?;
    Ok(())
}
fn print(v: Value) -> Result<()> {
    println!("{}", serde_json::to_string_pretty(&v)?);
    Ok(())
}
fn position(db: &Database, key: &str) -> Result<usize> {
    db.users
        .iter()
        .position(|u| {
            if let Ok(id) = key.parse::<u64>() {
                u.id == id
            } else {
                u.username == key
            }
        })
        .context("user not found")
}
fn remove(list: &mut Value, index: usize, end: Option<usize>) -> Result<()> {
    let items = list.as_array_mut().context("no entries")?;
    let end = end.unwrap_or(index);
    ensure!(index <= end && end < items.len(), "index outside list");
    items.drain(index..=end);
    Ok(())
}

fn flags(options: Options, config: bool) -> Result<Vec<(String, String)>> {
    let mut iter = options.flags.into_iter().peekable();
    let mut out = vec![];
    while let Some(raw) = iter.next() {
        let (name, explicit) = raw
            .split_once('=')
            .map_or((raw.as_str(), None), |(k, v)| (k, Some(v)));
        let key = match name {
            "-u" => "username",
            "-p" if config => "port",
            "-p" => "password",
            "-k" => "key",
            "-t" => "cert",
            "-l" => "log",
            "--baseurl" | "--base-url" => "baseURL",
            "--file-mode" => "fileMode",
            "--dir-mode" => "dirMode",
            "--disable-exec" => "disableExec",
            "--disable-thumbnails" => "disableThumbnails",
            "--disable-preview-resize" => "disablePreviewResize",
            "--disable-type-detection-by-header" => "disableTypeDetectionByHeader",
            "--disable-image-resolution-calc" => "disableImageResolutionCalc",
            "--follow-external-symlinks" => "followExternalSymlinks",
            "--token-expiration-time" => "tokenExpirationTime",
            "-s" => "signup",
            "-r" => "root",
            "-a" => "address",
            "-b" => "baseURL",
            _ => name.strip_prefix("--").context("expected --flag")?,
        };
        let value = if let Some(v) = explicit {
            v.to_owned()
        } else if iter.peek().is_some_and(|v| !v.starts_with('-')) {
            iter.next().unwrap()
        } else {
            "true".into()
        };
        out.push((key.to_owned(), value));
    }
    Ok(out)
}
fn user_option(v: &mut Value, k: &str, val: &str) -> Result<()> {
    match k {
        "username" | "scope" | "locale" | "aceEditorTheme" => v[k] = json!(val),
        "viewMode" => {
            ensure!(
                matches!(val, "list" | "mosaic" | "mosaic gallery"),
                "invalid view mode"
            );
            v[k] = json!(val);
        }
        "commands" => {
            v[k] = json!(
                val.split(',')
                    .filter(|cmd| !cmd.is_empty())
                    .collect::<Vec<_>>()
            )
        }
        "sorting.by" => v["sorting"]["by"] = json!(val),
        "sorting.asc" => v["sorting"]["asc"] = json!(val.parse::<bool>()?),
        "lockPassword"
        | "singleClick"
        | "redirectAfterCopyMove"
        | "dateFormat"
        | "hideDotfiles" => v[k] = json!(val.parse::<bool>()?),
        _ if k.starts_with("perm.") => {
            let p = &k[5..];
            ensure!(
                matches!(
                    p,
                    "admin"
                        | "execute"
                        | "create"
                        | "modify"
                        | "rename"
                        | "delete"
                        | "share"
                        | "download"
                ),
                "unknown permission"
            );
            v["perm"][p] = json!(val.parse::<bool>()?);
        }
        _ => bail!("unknown user option {k}"),
    }
    Ok(())
}
fn configure(db: &mut Database, opts: Options) -> Result<()> {
    let fields = flags(opts, true)?;
    if let Some((_, method)) = fields.iter().find(|(k, _)| k == "auth.method")
        && db.settings["authMethod"] != *method
    {
        db.auther = json!({});
        db.settings["authMethod"] = json!(method);
    }
    for (key, value) in fields {
        let k = key.as_str();
        let setting = &mut db.settings;
        match k {
            "auth.method" => (),
            "auth.header" | "auth.command" => db.auther[&k[5..]] = json!(value),
            "auth.logoutPage" => setting["logoutPage"] = json!(value),
            "recaptcha.key" | "recaptcha.secret" | "recaptcha.host" => {
                if db.auther["recaptcha"].is_null() {
                    db.auther["recaptcha"] = json!({"host":"https://www.google.com"});
                }
                db.auther["recaptcha"][&k[10..]] = json!(value);
            }
            "root" | "port" | "address" | "baseURL" | "socket" | "log" | "tokenExpirationTime" => {
                db.server[k] = json!(value)
            }
            "cert" => db.server["tlsCert"] = json!(value),
            "key" => db.server["tlsKey"] = json!(value),
            "followExternalSymlinks" => db.server[k] = json!(value.parse::<bool>()?),
            "disableExec"
            | "disableThumbnails"
            | "disablePreviewResize"
            | "disableTypeDetectionByHeader"
            | "disableImageResolutionCalc" => {
                let name = match k {
                    "disableExec" => "enableExec",
                    "disableThumbnails" => "enableThumbnails",
                    "disablePreviewResize" => "resizePreview",
                    "disableTypeDetectionByHeader" => "typeDetectionByHeader",
                    _ => "imageResolutionCalculation",
                };
                db.server[name] = json!(!value.parse::<bool>()?);
            }
            "signup" | "hideLoginButton" | "createUserDir" | "teamIsolation" => {
                setting[k] = json!(value.parse::<bool>()?)
            }
            "userHomeBasePath" => setting[k] = json!(value),
            "minimumPasswordLength" => setting[k] = json!(value.parse::<u32>()?),
            "fileMode" | "dirMode" => {
                setting[k] = json!(u32::from_str_radix(value.trim_start_matches("0o"), 8)?)
            }
            "shell" => setting[k] = json!(shell_words::split(&value)?),
            "branding.disableExternal" | "branding.disableUsedPercentage" => {
                setting["branding"][&k[9..]] = json!(value.parse::<bool>()?)
            }
            "branding.name" | "branding.files" | "branding.theme" | "branding.color" => {
                setting["branding"][&k[9..]] = json!(value)
            }
            "tus.chunkSize" | "tus.retryCount" => {
                setting["tus"][&k[4..]] = json!(value.parse::<u64>()?)
            }
            _ => user_option(
                &mut setting["defaults"],
                k.trim_start_matches("defaults."),
                &value,
            )?,
        }
    }
    Ok(())
}

fn password(db: &Database, p: &str) -> Result<String> {
    accounts::hash_password(db, p)
        .map_err(|_| anyhow::anyhow!("password does not meet requirements"))
}
fn change_user(
    db: &mut Database,
    mut v: Value,
    options: Options,
    index: Option<usize>,
) -> Result<()> {
    for (k, val) in flags(options, false)? {
        if k == "password" {
            v["password"] = json!(password(db, &val)?);
        } else {
            user_option(&mut v, &k, &val)?;
        }
    }
    let mut user: User = serde_json::from_value(v)?;
    if user.scope.is_empty() && db.settings["createUserDir"] == true {
        ensure!(
            !user.username.contains(['/', '\\']) && !matches!(user.username.as_str(), "." | ".."),
            "invalid home"
        );
        user.scope = format!(
            "{}/{}",
            db.settings["userHomeBasePath"].as_str().unwrap_or("/users"),
            user.username
        );
    }
    let scope = clean(&user.scope)?;
    if let Some(i) = index {
        db.users[i] = user;
    } else {
        db.next_user += 1;
        db.users.push(user);
    }
    db.validate()?;
    if let Some(root) = db.server["root"].as_str().filter(|p| !p.is_empty()) {
        let home = files::resolve(Path::new(root), &scope)
            .map_err(|_| anyhow::anyhow!("invalid scope"))?;
        fs::create_dir_all(home)?;
    }
    Ok(())
}

impl Admin {
    pub fn run(self, path: &Path) -> Result<()> {
        match &self {
            Self::Docs { out } => return docs(out),
            Self::Completion(shell) => {
                shell.write();
                return Ok(());
            }
            Self::Version => {
                println!("File Browser HY Rust {}", crate::backend_version());
                return Ok(());
            }
            Self::Hash { password } => {
                ensure!(password.len() <= 72, "password too long");
                println!("{}", bcrypt::hash(password, 10)?);
                return Ok(());
            }
            Self::Config(Config::Init(_)) => {
                let mut db = Database::new(&random())?;
                db.users.clear();
                db.next_user = 1;
                if let Self::Config(Config::Init(opts)) = self {
                    configure(&mut db, opts)?;
                }
                db.save(path, true)?;
                println!(
                    "Initialized. Create the first account with users add NAME PASSWORD --perm.admin"
                );
                return Ok(());
            }
            _ => (),
        }
        let _lock = runtime::lock(path, false)?;
        let create = matches!(self, Self::Config(Config::Import { .. })) && !path.try_exists()?;
        let mut db = if create {
            let mut db = Database::new(&random())?;
            db.users.clear();
            db.next_user = 1;
            db
        } else {
            runtime::load(path)?
        };
        match self {
            Self::Config(cmd) => {
                let mut data =
                    json!({"settings":db.settings,"server":db.server,"auther":db.auther});
                match cmd {
                    Config::Cat => {
                        if let Some(c) = data["auther"]["recaptcha"].as_object_mut() {
                            c.remove("secret");
                        }
                        return print(data);
                    }
                    Config::Export { file } => return export(&file, &data),
                    Config::Import { file } => {
                        let data = import(&file)?;
                        ensure!(
                            data["settings"].is_object() && data["server"].is_object(),
                            "missing configuration"
                        );
                        db.settings = data["settings"].clone();
                        db.server = data["server"].clone();
                        db.auther = data["auther"].clone();
                    }
                    Config::Set(opts) => configure(&mut db, opts)?,
                    Config::Init(_) => unreachable!(),
                }
            }
            Self::Users(cmd) => match cmd {
                Users::Ls => {
                    return print(json!(db.users.iter().map(User::public).collect::<Vec<_>>()));
                }
                Users::Find { user } => return print(db.users[position(&db, &user)?].public()),
                Users::Export { file } => return export(&file, &json!(db.users)),
                Users::Import {
                    file,
                    overwrite,
                    replace,
                } => {
                    let imported: Vec<Value> = serde_json::from_value(import(&file)?)?;
                    if replace {
                        export(
                            &path.with_added_extension("users.backup.json"),
                            &json!(db.users),
                        )?;
                        db.users.clear();
                        db.teams.iter_mut().for_each(|t| t.members.clear());
                        db.shares.clear();
                    }
                    for mut raw in imported {
                        let id = raw["id"].as_u64().unwrap_or_default();
                        if let Some(i) = db.users.iter().position(|u| u.id == id) {
                            ensure!(overwrite, "account already exists");
                            db.users[i] = serde_json::from_value(raw)?;
                        } else {
                            raw["id"] = json!(db.next_user);
                            db.next_user += 1;
                            db.users.push(serde_json::from_value(raw)?);
                        }
                    }
                }
                Users::Add {
                    username,
                    password: p,
                    options,
                } => {
                    let mut v = db.settings["defaults"].clone();
                    v["id"] = json!(db.next_user);
                    v["username"] = json!(username);
                    v["password"] = json!(password(&db, &p)?);
                    change_user(&mut db, v, options, None)?;
                }
                Users::Update { user, options } => {
                    let i = position(&db, &user)?;
                    let v = json!(db.users[i]);
                    change_user(&mut db, v, options, Some(i))?;
                }
                Users::Rm { user } => {
                    let i = position(&db, &user)?;
                    let id = db.users.remove(i).id;
                    for t in &mut db.teams {
                        t.members.retain(|m| m.user != id);
                    }
                    db.shares.retain(|s| s.user != id);
                }
            },
            Self::Rules {
                username,
                id,
                action,
            } => {
                let list = if let Some(key) = username.or_else(|| id.map(|n| n.to_string())) {
                    let i = position(&db, &key)?;
                    &mut db.users[i].rules
                } else {
                    &mut db.settings["rules"]
                };
                match action {
                    Rules::Ls => return print(list.clone()),
                    Rules::Add { path, allow, regex } => {
                        let item = if regex {
                            json!({"regex":true,"path":"","allow":allow,"regexp":{"raw":path}})
                        } else {
                            json!({"regex":false,"path":clean(&path)?,"allow":allow,"regexp":null})
                        };
                        list.as_array_mut().context("invalid rules")?.push(item);
                    }
                    Rules::Rm {
                        index,
                        end,
                        flag_index,
                    } => {
                        ensure!(
                            flag_index.is_none_or(|v| v == index),
                            "conflicting rule indices"
                        );
                        remove(list, index, end)?;
                    }
                }
            }
            Self::Cmds(cmd) => {
                let hooks = &mut db.settings["commands"];
                match cmd {
                    Commands::Ls => return print(hooks.clone()),
                    Commands::Add { event, command } => {
                        let (when, op) = event.split_once('_').context("invalid event")?;
                        ensure!(
                            matches!(when, "before" | "after")
                                && matches!(op, "copy" | "delete" | "rename" | "save" | "upload"),
                            "invalid event"
                        );
                        if hooks[&event].is_null() {
                            hooks[&event] = json!([]);
                        }
                        hooks[&event]
                            .as_array_mut()
                            .context("invalid hooks")?
                            .push(json!(command.join(" ")));
                    }
                    Commands::Rm { event, index, end } => remove(&mut hooks[event], index, end)?,
                }
            }
            _ => unreachable!(),
        }
        db.sessions.clear();
        db.save(path, create)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn yaml_field_roundtrip_preserves_hook_names() {
        let original = json!({"settings":{"commands":{"after_upload":["echo done"]},"defaults":{"viewMode":"list"}},
            "server":{"imageResolutionCalculation":true,"baseURL":"/app"}});
        let mut data = original.clone();
        yaml_fields(&mut data, true).unwrap();
        assert_eq!(data["server"]["imageresolutioncal"], true);
        assert_eq!(data["settings"]["defaults"]["viewmode"], "list");
        yaml_fields(&mut data, false).unwrap();
        assert_eq!(data, original);
        let mut ambiguous = json!({"viewmode":"list","viewMode":"mosaic"});
        assert!(yaml_fields(&mut ambiguous, false).is_err());
    }
    #[test]
    fn short_option_depends_on_command() {
        for (config, key) in [(true, "port"), (false, "password")] {
            let opts = Options {
                flags: vec!["-p".into(), "8181".into()],
            };
            assert_eq!(
                flags(opts, config).unwrap(),
                [(key.to_owned(), "8181".to_owned())]
            );
        }
    }
}
