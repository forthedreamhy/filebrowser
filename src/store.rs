use anyhow::{Context, Result, ensure};
#[cfg(unix)]
use bbolt_rs::{Bolt, BucketApi, DbApi, TxApi};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{collections::HashSet, path::Path};
use tempfile::NamedTempFile;

#[derive(Clone, Default, Serialize, Deserialize)]
#[serde(default)]
pub struct Permissions {
    pub admin: bool,
    pub create: bool,
    pub delete: bool,
    pub modify: bool,
    pub rename: bool,
    pub download: bool,
    pub share: bool,
    pub execute: bool,
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct User {
    pub id: u64,
    pub username: String,
    pub password: String,
    pub scope: String,
    pub perm: Permissions,
    #[serde(default)]
    pub lock_password: bool,
    #[serde(default)]
    pub hide_dotfiles: bool,
    #[serde(default)]
    pub rules: Value,
    #[serde(flatten)]
    pub profile: serde_json::Map<String, Value>,
}

impl User {
    pub fn public(&self) -> Value {
        let mut result = json!(self);
        result.as_object_mut().unwrap().remove("password");
        result
    }
}

#[derive(Clone, Serialize, Deserialize)]
pub struct Team {
    #[serde(default)]
    pub id: u64,
    pub name: String,
    pub scope: String,
    // Go marshals an uninitialized member slice as null.
    #[serde(default, deserialize_with = "team_members")]
    pub members: Vec<Member>,
}

fn team_members<'de, D: serde::Deserializer<'de>>(
    de: D,
) -> std::result::Result<Vec<Member>, D::Error> {
    Ok(Option::<Vec<Member>>::deserialize(de)?.unwrap_or_default())
}

#[derive(Clone, Serialize, Deserialize)]
pub struct Member {
    #[serde(rename = "userID")]
    pub user: u64,
    #[serde(rename = "readOnly")]
    pub read_only: bool,
}

#[derive(Clone, Serialize, Deserialize)]
pub struct Share {
    pub hash: String,
    pub path: String,
    #[serde(rename = "userID")]
    pub user: u64,
    #[serde(default, rename = "teamID")]
    pub team: u64,
    #[serde(default, rename = "ownerScope")]
    pub scope: String,
    pub expire: i64,
    #[serde(default)]
    pub password_hash: String,
    #[serde(default)]
    pub token: String,
}

impl Share {
    pub fn public(&self) -> Value {
        json!({"hash":self.hash,"path":self.path,"userID":self.user,"expire":self.expire,"hasPassword":!self.password_hash.is_empty()})
    }
}

#[derive(Clone, Serialize, Deserialize)]
pub struct Database {
    pub version: u32,
    #[serde(default)]
    pub auther: Value,
    #[serde(default)]
    pub server: Value,
    #[serde(default = "random")]
    pub signing_key: String,
    #[serde(default)]
    pub sessions: std::collections::HashMap<String, super::Session>,
    pub users: Vec<User>,
    pub teams: Vec<Team>,
    pub shares: Vec<Share>,
    pub settings: Value,
    pub next_user: u64,
    pub next_team: u64,
}

pub fn random() -> String {
    use rand::distr::{Alphanumeric, SampleString};
    Alphanumeric.sample_string(&mut rand::rng(), 32)
}

pub fn clean(raw: &str) -> Result<String> {
    ensure!(
        !raw.contains(['\0', '\\']) && raw.len() <= 4096,
        "invalid path"
    );
    let mut out = Vec::new();
    for part in raw.split('/') {
        match part {
            "" | "." => continue,
            ".." => anyhow::bail!("parent component"),
            #[cfg(windows)]
            _ if part.contains(':') || part.ends_with(['.', ' ']) => {
                anyhow::bail!("invalid Windows path")
            }
            _ => out.push(part),
        }
    }
    Ok(format!("/{}", out.join("/")))
}

pub fn within(path: &str, base: &str) -> bool {
    Path::new(path).starts_with(base)
}

pub struct Rule {
    pattern: Option<regex::Regex>,
    path: String,
    allow: bool,
}

impl Rule {
    pub fn compile(value: &Value) -> Result<Vec<Self>> {
        if value.is_null() {
            return Ok(vec![]);
        }
        value
            .as_array()
            .context("expected rules array")?
            .iter()
            .map(|r| {
                let pattern = if r["regex"] == true {
                    Some(regex::Regex::new(
                        r["regexp"]["raw"].as_str().context("missing pattern")?,
                    )?)
                } else {
                    None
                };
                Ok(Self {
                    pattern,
                    path: r["path"].as_str().unwrap_or("").into(),
                    allow: r["allow"].as_bool().context("invalid rule")?,
                })
            })
            .collect()
    }
    pub fn check(&self, path: &str) -> Option<bool> {
        let matches = match &self.pattern {
            Some(regex) => regex.is_match(path),
            None => {
                path == self.path
                    || path.starts_with(&format!("{}/", self.path.trim_end_matches('/')))
            }
        };
        matches.then_some(self.allow)
    }
}

impl Database {
    pub fn new(password: &str) -> Result<Self> {
        let defaults = json!({"scope":".","locale":"en","viewMode":"list","singleClick":false,"redirectAfterCopyMove":false,
            "sorting":{"by":"name","asc":false},"perm":{"admin":false,"execute":true,"download":true,"create":true,
            "modify":true,"delete":true,"rename":true,"share":true},"commands":[],"hideDotfiles":false,"dateFormat":false,"aceEditorTheme":""});
        let mut admin = defaults.clone();
        admin["username"] = json!("admin");
        admin["id"] = json!(1);
        admin["password"] = json!(bcrypt::hash(password, 10)?);
        admin["perm"]["admin"] = json!(true);
        Ok(Self {
            version: 1,
            signing_key: random(),
            sessions: Default::default(),
            auther: json!({"recaptcha":null}),
            server: json!({"root":".","baseURL":"","socket":"","tlsKey":"","tlsCert":"","port":"8080",
            "address":"127.0.0.1","log":"stdout","enableThumbnails":true,"resizePreview":true,
            "enableExec":false,"typeDetectionByHeader":true,"imageResolutionCalculation":true,
            "authHook":"","tokenExpirationTime":"2h","followExternalSymlinks":false}),
            users: vec![serde_json::from_value(admin)?],
            teams: vec![],
            shares: vec![],
            next_user: 2,
            next_team: 1,
            settings: json!({"authMethod":"json","defaults":defaults,"signup":false,"hideLoginButton":false,
            "teamIsolation":false,"createUserDir":false,"userHomeBasePath":"/users","minimumPasswordLength":12,
            "branding":{"name":"","theme":"","color":"","disableExternal":false,"disableUsedPercentage":false,"files":""},
            "fileMode":0o640,"dirMode":0o750,"logoutPage":"/login","hideDotfiles":false,
            "commands":{"before_copy":[],"after_copy":[],"before_rename":[],"after_rename":[],
            "before_save":[],"after_save":[],"before_upload":[],"after_upload":[],"before_delete":[],"after_delete":[]},
            "shell":[],"rules":[],"tus":{"chunkSize":10485760,"retryCount":5}}),
        })
    }

    #[cfg(not(unix))]
    pub fn migrate(_: &Path) -> Result<Self> {
        anyhow::bail!(
            "Convert the stopped BoltDB backup on Linux or WSL, then copy the JSON database"
        )
    }

    #[cfg(unix)]
    // Storm stores JSON values in top-level buckets named after Go structs.
    pub fn migrate(source: &Path) -> Result<Self> {
        ensure!(source.is_file(), "expected a BoltDB backup");
        let db = Bolt::open_ro(source)?;
        let tx = db.begin()?;
        let config = tx.bucket("config").context("missing config")?;
        ensure!(
            config.get("version") == Some(b"2".as_slice()),
            "unsupported Bolt schema"
        );
        let mut settings: Value =
            serde_json::from_slice(config.get("settings").context("missing settings")?)?;
        let auther = serde_json::from_slice(config.get("auther").unwrap_or(b"{}"))?;
        let server = serde_json::from_slice(config.get("server").unwrap_or(b"{}"))?;
        settings
            .as_object_mut()
            .context("invalid settings")?
            .remove("key");
        macro_rules! rows {
            ($bucket:literal,$ty:ty) => {{
                let mut records = Vec::new();
                if let Some(bucket) = tx.bucket($bucket) {
                    for (_, data) in bucket.iter_entries() {
                        records.push(serde_json::from_slice::<$ty>(data).context($bucket)?);
                    }
                }
                records
            }};
        }
        let users = rows!("User", User);
        ensure!(!users.is_empty(), "missing users in backup");
        let teams = rows!("Team", Team);
        let mut shares = rows!("Link", Share);
        let old_scopes = tx.bucket("legacyShareScopes");
        for link in &mut shares {
            if link.scope.is_empty() {
                if let Some(scope) = old_scopes
                    .as_ref()
                    .and_then(|b| b.get(link.user.to_string()))
                {
                    link.scope = std::str::from_utf8(scope)?.into();
                } else if let Some(owner) =
                    users.iter().find(|u| u.id == link.user && link.team == 0)
                {
                    link.scope = clean(&owner.scope)?;
                }
            }
        }
        // Storm stores the last allocated integer, even after deletion.
        // Explicitly imported IDs may also be higher than the counter.
        let sequence = |bucket: &str| -> Result<u64> {
            let Some(records) = tx.bucket(bucket) else {
                return Ok(0);
            };
            let Some(meta) = records.bucket("__storm_metadata") else {
                return Ok(0);
            };
            let Some(bytes) = meta.get("IDcounter") else {
                return Ok(0);
            };
            Ok(u64::from_be_bytes(
                bytes.try_into().context("invalid Storm counter")?,
            ))
        };
        let next_user = users
            .iter()
            .map(|u| u.id)
            .chain(shares.iter().map(|s| s.user))
            .chain([sequence("User")?])
            .max()
            .unwrap_or(0)
            .checked_add(1)
            .context("invalid ID")?;
        let next_team = teams
            .iter()
            .map(|t| t.id)
            .chain(shares.iter().map(|s| s.team))
            .chain([sequence("Team")?])
            .max()
            .unwrap_or(0)
            .checked_add(1)
            .context("invalid ID")?;
        Ok(Self {
            version: 1,
            signing_key: random(),
            sessions: Default::default(),
            auther,
            server,
            users,
            teams,
            shares,
            settings,
            next_user,
            next_team,
        })
    }

    pub fn validate(&mut self) -> Result<()> {
        ensure!(
            self.version == 1 && self.signing_key.len() >= 32,
            "invalid database version or signing key"
        );
        if self.auther.is_null() {
            self.auther = json!({})
        }
        if self.server.is_null() {
            self.server = json!({})
        }
        ensure!(
            self.auther.is_object() && self.server.is_object(),
            "invalid server settings"
        );
        match self.settings["authMethod"].as_str() {
            Some("json") => {
                let c = &self.auther["recaptcha"];
                if c["secret"].as_str().is_some_and(|v| !v.is_empty()) {
                    ensure!(
                        c["key"].as_str().is_some_and(|v| !v.is_empty()),
                        "missing reCAPTCHA key"
                    );
                    let url =
                        reqwest::Url::parse(c["host"].as_str().context("missing reCAPTCHA host")?)?;
                    ensure!(
                        url.scheme() == "https"
                            && url.host_str().is_some()
                            && url.path() == "/"
                            && url.query().is_none()
                            && url.fragment().is_none(),
                        "invalid reCAPTCHA host"
                    );
                }
            }
            Some("proxy") => {
                axum::http::HeaderName::try_from(
                    self.auther["header"]
                        .as_str()
                        .context("missing proxy header")?,
                )?;
            }
            Some("hook") => ensure!(
                self.auther["command"]
                    .as_str()
                    .is_some_and(|s| !s.trim().is_empty()),
                "missing authentication hook"
            ),
            Some("noauth") => ensure!(
                (self.users.is_empty() && self.next_user == 1)
                    || self.users.iter().any(|u| u.id == 1),
                "noauth requires user 1"
            ),
            _ => anyhow::bail!("invalid authentication method"),
        }
        self.settings
            .as_object_mut()
            .context("invalid settings")?
            .remove("key");
        ensure!(
            (self.users.is_empty() && self.next_user == 1)
                || self.users.iter().any(|u| u.perm.admin),
            "missing administrator"
        );
        let isolated = self.settings["teamIsolation"] == true;
        ensure!(isolated || self.teams.is_empty(), "teams require isolation");
        ensure!(
            !isolated || self.settings["signup"] != true || self.settings["createUserDir"] == true,
            "signup requires individual home directories when isolated"
        );
        ensure!(
            self.settings["tus"].is_null() || self.settings["tus"].is_object(),
            "invalid tus settings"
        );
        ensure!(
            self.settings["defaults"].is_object() && self.settings["defaults"]["perm"].is_object(),
            "invalid defaults"
        );
        let mut roots = HashSet::new();
        let mut add_root = |scope: &str| -> Result<()> {
            ensure!(
                scope != "/"
                    && !scope.contains(':')
                    && scope.split('/').all(|s| s.trim() == s && !s.ends_with('.'))
                    && roots.insert(scope.to_lowercase()),
                "invalid or duplicate scope"
            );
            Ok(())
        };
        let mut accounts = HashSet::new();
        let mut names = HashSet::new();
        // Match settings.Storage.Get on older BoltDB records with zero defaults.
        for (key, default) in [
            ("userHomeBasePath", json!("/users")),
            ("logoutPage", json!("/login")),
            ("minimumPasswordLength", json!(12)),
            ("fileMode", json!(0o640)),
            ("dirMode", json!(0o750)),
        ] {
            if self.settings[key].is_null() || self.settings[key] == "" || self.settings[key] == 0 {
                self.settings[key] = default;
            }
        }
        for (key, default) in [("rules", json!([])), ("commands", json!({}))] {
            if self.settings[key].is_null() {
                self.settings[key] = default;
            }
        }
        if self.settings["tus"]["chunkSize"]
            .as_u64()
            .unwrap_or_default()
            == 0
        {
            self.settings["tus"] = json!({"chunkSize":10485760,"retryCount":5});
        }
        Rule::compile(&self.settings["rules"])?;
        for u in &mut self.users {
            ensure!(
                u.id > 0
                    && u.id < self.next_user
                    && accounts.insert(u.id)
                    && !u.username.trim().is_empty()
                    && names.insert(u.username.clone()),
                "invalid or duplicate account"
            );
            ensure!(
                u.password.parse::<bcrypt::HashParts>().is_ok(),
                "invalid bcrypt password for account {}",
                u.id
            );
            u.scope = clean(&u.scope)?;
            if isolated && !u.perm.admin {
                add_root(&u.scope)?;
            }
            if u.rules.is_null() {
                u.rules = json!([]);
            }
            Rule::compile(&u.rules)?;
            for (key, default) in [
                ("locale", json!("")),
                ("singleClick", json!(false)),
                ("redirectAfterCopyMove", json!(false)),
                ("dateFormat", json!(false)),
                ("aceEditorTheme", json!("")),
            ] {
                u.profile.entry(key).or_insert(default);
            }
            if u.profile
                .get("viewMode")
                .and_then(Value::as_str)
                .is_none_or(str::is_empty)
            {
                u.profile.insert("viewMode".into(), json!("list"));
            }
            let sorting = u.profile.entry("sorting").or_insert(json!({}));
            if sorting.is_null() {
                *sorting = json!({});
            }
            ensure!(sorting.is_object(), "invalid sorting");
            if sorting["by"].as_str().is_none_or(str::is_empty) {
                sorting["by"] = json!("name");
            }
            if !sorting["asc"].is_boolean() {
                sorting["asc"] = json!(false);
            }
            if !u.profile.get("commands").is_some_and(Value::is_array) {
                u.profile.insert("commands".into(), json!([]));
            }
        }
        names.clear();
        let mut ids = HashSet::new();
        for t in &mut self.teams {
            t.name = t.name.trim().to_owned();
            ensure!(
                t.id > 0
                    && t.id < self.next_team
                    && ids.insert(t.id)
                    && !t.name.is_empty()
                    && names.insert(t.name.to_lowercase()),
                "invalid or duplicate team"
            );
            t.scope = clean(&t.scope)?;
            add_root(&t.scope)?;
            let mut members = HashSet::new();
            ensure!(
                t.members
                    .iter()
                    .all(|m| accounts.contains(&m.user) && members.insert(m.user)),
                "invalid team member"
            );
        }
        for root in &roots {
            for parent in Path::new(root).ancestors().skip(1) {
                ensure!(
                    !roots.contains(parent.to_str().unwrap()),
                    "overlapping scopes"
                );
            }
        }
        self.sessions
            .retain(|_, s| accounts.contains(&s.id) && (s.team == 0 || ids.contains(&s.team)));
        let mut hashes = HashSet::new();
        for s in &mut self.shares {
            ensure!(
                !s.hash.is_empty() && hashes.insert(s.hash.clone()),
                "invalid share"
            );
            s.path = clean(&s.path)?;
            if !s.scope.is_empty() {
                s.scope = clean(&s.scope)?;
            }
            if !s.password_hash.is_empty() {
                ensure!(
                    s.password_hash.parse::<bcrypt::HashParts>().is_ok(),
                    "invalid share password hash"
                );
                if s.token.is_empty() {
                    s.token = random();
                }
            }
        }
        Ok(())
    }

    pub fn save(&mut self, path: &Path, create: bool) -> Result<()> {
        self.validate()?;
        let dir = path.parent().context("missing parent")?;
        let mut tmp = NamedTempFile::new_in(dir)?;
        {
            use std::io::Write;
            let mut writer = std::io::BufWriter::new(&mut tmp);
            serde_json::to_writer(&mut writer, &self)?;
            writer.flush()?;
        }
        tmp.as_file().sync_all()?;
        if create {
            tmp.persist_noclobber(path)?;
        } else {
            tmp.persist(path)?;
        }
        #[cfg(unix)]
        std::fs::File::open(dir)?.sync_all()?;
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn virtual_paths_are_canonical() {
        assert_eq!(clean("team//./合同/").unwrap(), "/team/合同");
        assert!(clean("/team/../other").is_err());
        assert!(clean("team\\other").is_err());
        assert!(!within("/team2", "/team"));
    }

    #[test]
    fn last_matching_rule_wins() {
        let rules = Rule::compile(&json!([
            {"path":"/docs","allow":false},
            {"regex":true,"regexp":{"raw":"^/docs/public/"},"allow":true}
        ]))
        .unwrap();
        let allowed = |p: &str| rules.iter().rev().find_map(|r| r.check(p)).unwrap_or(true);
        assert!(allowed("/docs/public/a"));
        assert!(!allowed("/docs/a"));
        assert!(allowed("/docs2"));
        assert!(
            Rule::compile(&json!([{"allow":false,"regex":true,"regexp":{"raw":"("}}])).is_err()
        );
    }

    #[test]
    fn invalid_team_configuration_is_not_committed() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("database.json");
        let mut db = Database::new("not-a-real-password").unwrap();
        db.settings["teamIsolation"] = json!(true);
        db.teams.push(Team {
            id: 1,
            name: "Design".into(),
            scope: "/design".into(),
            members: vec![],
        });
        db.next_team = 3;
        db.save(&path, true).unwrap();
        let original = std::fs::read(&path).unwrap();
        assert!(db.save(&path, true).is_err());
        db.teams.push(Team {
            id: 2,
            name: "Design subgroup".into(),
            scope: "/Design/sub".into(),
            members: vec![],
        });
        assert!(db.save(&path, false).is_err());
        db.teams[1].scope = "/separate".into();
        db.teams[1].members.push(Member {
            user: 44,
            read_only: false,
        });
        assert!(db.save(&path, false).is_err());
        assert_eq!(std::fs::read(&path).unwrap(), original);
    }

    #[test]
    fn public_outputs_hide_secret_fields() {
        let user: User = serde_json::from_value(
            json!({"id":2,"username":"test","password":"secret","scope":"/","perm":{}}),
        )
        .unwrap();
        assert!(user.public().get("password").is_none());
        let link:Share=serde_json::from_value(json!({"hash":"public","userID":2,"path":"/","expire":0,"password_hash":"secret","token":"secret"})).unwrap();
        let out = link.public();
        assert_eq!(out["hasPassword"], true);
        assert!(out.get("token").is_none() && out.get("password_hash").is_none());
    }
}
