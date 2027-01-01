use super::*;
use accounts::{hash_password, verify};
use jsonwebtoken::{Algorithm, DecodingKey, EncodingKey, Validation, decode, encode};
use std::time::Duration;

#[derive(serde::Deserialize)]
struct Claims {
    sid: String,
    jti: String,
    exp: i64,
}

impl App {
    pub fn session(&self, r: &Request) -> Result<Session> {
        let mut check = Validation::new(Algorithm::HS256);
        check.validate_exp = false;
        let claims = decode::<Claims>(
            r.token(),
            &DecodingKey::from_secret(self.db.signing_key.as_bytes()),
            &check,
        )
        .map_err(|_| LOGIN)?
        .claims;
        let s = self.db.sessions.get(&claims.sid).ok_or(LOGIN)?;
        if claims.jti != s.jti
            && (s.previous.is_empty() || claims.jti != s.previous || now() - s.rotated >= 10)
        {
            return Err(LOGIN);
        }
        if claims.exp <= now() || s.expires <= now() {
            let cfg = &self.db.settings;
            if !(r.route == "renew"
                && cfg["authMethod"] == "proxy"
                && cfg["logoutPage"]
                    .as_str()
                    .is_some_and(|l| !l.is_empty() && l != "/login")
                && self
                    .db
                    .users
                    .iter()
                    .any(|u| u.id == s.id && u.username == self.identity(r)))
            {
                return Err(LOGIN);
            }
        }
        let mut current = s.clone();
        current.jti = claims.jti;
        Ok(current)
    }

    pub fn issue(&mut self, r: &Request, mut s: Session, rotate: bool) -> Result<Response> {
        let user = self.effective(s.id, s.team)?;
        let mut claims = user.public();
        for k in ["rules", "scope", "sorting"] {
            claims.as_object_mut().unwrap().remove(k);
        }
        if self.db.settings["teamIsolation"] == true {
            claims["teamID"] = json!(s.team);
        }
        let mut db = self.db.clone();
        let switching = r.route.ends_with("/switch");
        let old = db.sessions.get(&s.sid);
        // Parallel renewals of the previous generation receive the same new token.
        if rotate && !switching && old.is_some_and(|v| v.jti != s.jti) {
            s = old.ok_or(LOGIN)?.clone();
        } else {
            s.previous = if switching { String::new() } else { s.jti };
            s.jti = random();
            s.rotated = now();
            s.issued = now();
            s.profile_updated = false;
            s.expires = s.issued + self.runtime.ttl;
            db.sessions.retain(|_, item| item.expires > now() - 86400);
            db.sessions.insert(s.sid.clone(), s.clone());
            self.commit(db)?;
        }
        let token=encode(&Default::default(),&json!({"user":claims,"sid":s.sid,"jti":s.jti,"exp":s.expires,"iat":s.issued,"iss":"File Browser"}),&EncodingKey::from_secret(self.db.signing_key.as_bytes())).map_err(|_|SERVER)?;
        Ok((
            axum::Extension(s),
            [("x-renew-token", "false"), ("content-type", "text/plain")],
            token,
        )
            .into_response())
    }
    fn identity<'a>(&self, r: &'a Request) -> &'a str {
        r.header(self.db.auther["header"].as_str().unwrap_or(""))
    }

    pub fn login(&mut self, r: &Request) -> Result<Response> {
        let id = match self.db.settings["authMethod"].as_str() {
            Some("noauth") => 1,
            Some("proxy") => {
                let username = self.identity(r);
                require(!username.trim().is_empty())?;
                match self.db.users.iter().find(|u| u.username == username) {
                    Some(u) => u.id,
                    None => self.provision(username, &random(), true, None)?,
                }
            }
            Some(method @ ("json" | "hook")) => {
                let body = r.json().map_err(|_| DENIED)?;
                let name = body["username"].as_str().ok_or(DENIED)?;
                let password = body["password"].as_str().ok_or(DENIED)?;
                if method == "json" {
                    captcha(&self.db.auther["recaptcha"], &body)?;
                }
                let mut external = None;
                if method == "hook" {
                    let fields = events::authenticate(&self.db.auther, name, password)?;
                    match fields.get("hook.action").map(String::as_str) {
                        Some("auth") => external = Some(fields),
                        Some("pass") => (),
                        _ => return Err(DENIED),
                    }
                }
                if let Some(fields) = external {
                    self.provision(name, password, true, Some(fields))?
                } else {
                    let user = self.db.users.iter().find(|u| u.username == name);
                    let hash = &user.unwrap_or(&self.db.users[0]).password;
                    require(verify(password, hash))?;
                    user.ok_or(DENIED)?.id
                }
            }
            _ => return Err(DENIED),
        };
        self.issue(
            r,
            Session {
                id,
                sid: random(),
                ..Default::default()
            },
            false,
        )
    }

    pub fn provision(
        &mut self,
        name: &str,
        password: &str,
        locked: bool,
        fields: Option<HashMap<String, String>>,
    ) -> Result<u64> {
        if name.trim().is_empty() || password.is_empty() {
            return Err(BAD);
        }
        let mut db = self.db.clone();
        let existing = db.users.iter().position(|u| u.username == name);
        let mut input = if let Some(i) = existing {
            if fields.is_none() {
                return Err(CONFLICT);
            }
            json!(db.users[i])
        } else {
            let mut v = db.settings["defaults"].clone();
            v["id"] = json!(db.next_user);
            v["username"] = json!(name);
            v["perm"]["admin"] = json!(false);
            v["perm"]["execute"] = json!(false);
            v["commands"] = json!([]);
            db.next_user += 1;
            v
        };
        input["lockPassword"] = json!(locked);
        if !input["password"]
            .as_str()
            .is_some_and(|h| verify(password, h))
        {
            input["password"] = json!(hash_password(&db, password)?);
        }
        let explicit = fields
            .as_ref()
            .is_some_and(|f| f.contains_key("user.scope"));
        if let Some(fields) = fields {
            for (key, value) in fields {
                let b = json!(value == "true");
                match key.strip_prefix("user.").unwrap_or("") {
                    k @ ("scope" | "locale" | "viewMode") => input[k] = json!(value),
                    k @ ("singleClick"
                    | "redirectAfterCopyMove"
                    | "hideDotfiles"
                    | "dateFormat") => input[k] = b,
                    "sorting.by" => input["sorting"]["by"] = json!(value),
                    "sorting.asc" => input["sorting"]["asc"] = b,
                    "commands" => {
                        input["commands"] = json!(value.split_whitespace().collect::<Vec<_>>())
                    }
                    k if k.starts_with("perm.") => input["perm"][&k[5..]] = b,
                    _ => (),
                }
            }
            if input["perm"]["admin"] == true {
                for k in [
                    "create", "modify", "delete", "rename", "download", "share", "execute",
                ] {
                    input["perm"][k] = json!(true);
                }
            }
        }
        let mut user: User = serde_json::from_value(input).map_err(|_| BAD)?;
        if existing.is_none() && !explicit {
            if db.settings["createUserDir"] == true {
                let safe = regex::Regex::new("[^a-zA-Z0-9@_.]+")
                    .unwrap()
                    .replace_all(&name.trim().replace("..", ""), "-")
                    .into_owned();
                if matches!(safe.as_str(), "" | "-" | ".") {
                    return Err(BAD);
                }
                let base = db.settings["userHomeBasePath"].as_str().unwrap_or("/users");
                user.scope = clean(&format!("{base}/{safe}")).map_err(|_| BAD)?;
                if db
                    .users
                    .iter()
                    .any(|u| u.scope.to_lowercase() == user.scope.to_lowercase())
                {
                    return Err(CONFLICT);
                }
            } else {
                require(db.settings["teamIsolation"] != true)?;
            }
        }
        let home = files::resolve(&self.root, &user.scope)?;
        let id = user.id;
        if let Some(i) = existing {
            if json!(user) == json!(db.users[i]) {
                return Ok(id);
            }
            db.users[i] = user;
            db.sessions.retain(|_, s| s.id != id);
        } else {
            db.users.push(user);
        }
        db.validate().map_err(|_| BAD)?;
        fs::create_dir_all(home)?;
        self.commit(db)?;
        Ok(id)
    }
}

fn captcha(config: &Value, body: &Value) -> Result<()> {
    let Some(secret) = config["secret"].as_str().filter(|s| !s.is_empty()) else {
        return Ok(());
    };
    let challenge = body["recaptcha"]
        .as_str()
        .filter(|s| !s.is_empty())
        .ok_or(DENIED)?;
    let host = config["host"].as_str().ok_or(SERVER)?.trim_end_matches('/');
    let result = reqwest::blocking::Client::builder()
        .redirect(reqwest::redirect::Policy::none())
        .timeout(Duration::from_secs(10))
        .build()
        .map_err(|_| SERVER)?
        .post(format!("{host}/recaptcha/api/siteverify"))
        .form(&[("secret", secret), ("response", challenge)])
        .send()
        .and_then(|v| v.error_for_status())
        .and_then(|v| v.json::<Value>())
        .map_err(|_| DENIED)?;
    require(result["success"] == true)
}
