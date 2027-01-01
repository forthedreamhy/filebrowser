use super::*;
use store::{Permissions, Team};

pub(crate) fn verify(password: &str, hash: &str) -> bool {
    password.len() <= 72 && bcrypt::verify(password, hash).unwrap_or(false)
}

fn field<'a>(v: &'a Value, k: &str) -> Result<&'a str> {
    v[k].as_str().ok_or(BAD)
}

pub(crate) fn hash_password(db: &Database, password: &str) -> Result<String> {
    if password.is_empty()
        || password.len() < db.settings["minimumPasswordLength"].as_u64().unwrap_or(12) as usize
        || password.len() > 72
        || include_str!("../users/assets/common-passwords.txt")
            .lines()
            .any(|p| p.trim() == password)
    {
        return Err(BAD);
    }
    bcrypt::hash(password, 10).map_err(|_| SERVER)
}

impl App {
    pub fn effective(&self, id: u64, team: u64) -> Result<User> {
        let mut user = self
            .db
            .users
            .iter()
            .find(|u| u.id == id)
            .cloned()
            .ok_or(DENIED)?;
        if team != 0 {
            let t = self.db.teams.iter().find(|t| t.id == team).ok_or(DENIED)?;
            let member = t.members.iter().find(|m| m.user == id).ok_or(DENIED)?;
            user.scope = t.scope.clone();
            user.perm.admin = false;
            user.perm.execute = false;
            user.profile.insert("commands".into(), json!([]));
            if member.read_only {
                user.perm = Permissions {
                    download: user.perm.download,
                    ..Default::default()
                }
            }
        }
        files::resolve(&self.root, &user.scope)?;
        Ok(user)
    }
    pub fn account(&mut self, r: &Request, s: &Session, user: &User) -> Result<Response> {
        let parts: Vec<_> = r.route.split('/').collect();
        let method = r.method.as_str();
        let admin = user.perm.admin;
        match (method, parts.as_slice()) {
            ("POST" | "GET", ["renew"]) => self.issue(r, s.clone(), true),
            ("POST", ["logout"]) => {
                let mut db = self.db.clone();
                db.sessions.remove(&s.sid);
                self.commit(db)?;
                self.uploads.retain(|_, u| u.sid != s.sid);
                Ok(Code::NO_CONTENT.into_response())
            }
            ("GET", ["teams", "mine"]) => json_response(
                self.db
                    .teams
                    .iter()
                    .filter_map(|t| {
                        t.members
                            .iter()
                            .find(|m| m.user == s.id)
                            .map(|m| json!({"id":t.id,"name":t.name,"readOnly":m.read_only}))
                    })
                    .collect::<Vec<_>>(),
            ),
            ("POST", ["teams", id, "switch"]) => self.issue(
                r,
                Session {
                    team: id.parse().map_err(|_| BAD)?,
                    ..s.clone()
                },
                true,
            ),
            ("GET", ["teams"]) if admin => json_response(&self.db.teams),
            ("POST", ["teams"]) if admin => self.team(r, 0),
            ("PUT" | "DELETE", ["teams", id]) if admin => {
                self.team(r, id.parse().map_err(|_| BAD)?)
            }
            ("GET", ["settings"]) if admin => {
                let mut settings = self.db.settings.clone();
                settings.as_object_mut().unwrap().retain(|key, _| {
                    matches!(
                        key.as_str(),
                        "authMethod"
                            | "branding"
                            | "commands"
                            | "createUserDir"
                            | "defaults"
                            | "hideLoginButton"
                            | "minimumPasswordLength"
                            | "rules"
                            | "shell"
                            | "signup"
                            | "teamIsolation"
                            | "tus"
                            | "userHomeBasePath"
                    )
                });
                json_response(settings)
            }
            ("PUT", ["settings"]) if admin => {
                let mut db = self.db.clone();
                let settings = r.json()?;
                for k in [
                    "teamIsolation",
                    "signup",
                    "createUserDir",
                    "userHomeBasePath",
                    "defaults",
                    "minimumPasswordLength",
                    "rules",
                    "branding",
                    "tus",
                    "hideLoginButton",
                ] {
                    if let Some(v) = settings.get(k) {
                        db.settings[k] = v.clone();
                    }
                }

                let defaults = &mut db.settings["defaults"];
                if !defaults.is_object() {
                    return Err(BAD);
                }
                if defaults["locale"].as_str().is_none_or(str::is_empty) {
                    defaults["locale"] = json!("en");
                }
                if defaults["viewMode"].as_str().is_none_or(str::is_empty) {
                    defaults["viewMode"] = json!("mosaic");
                }
                if defaults["commands"].is_null() {
                    defaults["commands"] = json!([]);
                }
                if db.settings["shell"].is_null() {
                    db.settings["shell"] = json!([]);
                }
                self.commit(db)?;
                ok()
            }
            ("GET", ["users"]) if admin => {
                let mut users = self
                    .db
                    .users
                    .iter()
                    .map(|u| {
                        let mut v = u.public();
                        v["password"] = json!("");
                        v
                    })
                    .collect::<Vec<_>>();
                users.sort_by_key(|u| u["id"].as_u64());
                json_response(users)
            }
            ("POST", ["users"]) if admin => self.create_user(r.json()?, user),
            ("POST", ["users", id, "revoke"]) if admin => {
                let id = id.parse().map_err(|_| BAD)?;
                if !self.db.users.iter().any(|u| u.id == id) {
                    return Err(MISSING);
                }
                let mut db = self.db.clone();
                db.sessions.retain(|_, s| s.id != id);
                self.commit(db)?;
                self.clear_uploads(id);
                Ok(Code::NO_CONTENT.into_response())
            }
            (_, ["users", id]) => {
                let id = id.parse().map_err(|_| BAD)?;
                require(admin || id == s.id)?;
                let target = self.db.users.iter().find(|u| u.id == id).ok_or(MISSING)?;
                match method {
                    "GET" => {
                        let mut out = target.public();
                        out["password"] = json!("");
                        if !admin {
                            out["scope"] = json!("");
                        }
                        json_response(out)
                    }
                    "DELETE" | "PUT" => self.change_user(r, user, id),
                    _ => Err(BAD),
                }
            }
            _ => Err(DENIED),
        }
    }
    fn clear_uploads(&mut self, id: u64) {
        self.uploads.retain(|_, u| u.owner != id);
    }
    fn team(&mut self, r: &Request, id: u64) -> Result<Response> {
        require(self.db.settings["teamIsolation"] == true)?;
        let mut db = self.db.clone();
        let mut affected = Vec::new();
        let mut previous = None;
        if r.method != Method::POST && id == 0 {
            return Err(BAD);
        }
        if r.method != Method::POST {
            let pos = db.teams.iter().position(|t| t.id == id).ok_or(MISSING)?;
            let old = db.teams.remove(pos);
            affected.extend(old.members.iter().map(|m| m.user));
            previous = Some(old);
        }
        let response = if r.method == Method::DELETE {
            db.shares.retain(|l| l.team != id);
            Code::NO_CONTENT.into_response()
        } else {
            let mut t: Team = serde_json::from_value(r.json()?).map_err(|_| BAD)?;
            if t.id != id {
                return Err(BAD);
            }
            if t.id == 0 {
                t.id = db.next_team;
                db.next_team += 1;
            }
            t.name = t.name.trim().into();
            if t.name.is_empty() || t.name.contains(['\r', '\n', '\0']) {
                return Err(BAD);
            }
            if db
                .teams
                .iter()
                .any(|other| other.name.to_lowercase() == t.name.to_lowercase())
            {
                return Err(CONFLICT);
            }
            t.scope = clean(&t.scope).map_err(|_| BAD)?;
            if !files::resolve(&self.root, &t.scope)?.is_dir() {
                return Err(BAD);
            }
            affected.extend(t.members.iter().map(|m| m.user));
            if let Some(old) = previous
                && old.scope == t.scope
            {
                affected.retain(|id| {
                    !old.members.iter().any(|m| {
                        m.user == *id
                            && t.members
                                .iter()
                                .any(|n| n.user == *id && n.read_only == m.read_only)
                    })
                });
            }
            db.shares.retain(|l| {
                l.team != t.id
                    || (l.scope == t.scope
                        && t.members.iter().any(|m| m.user == l.user && !m.read_only))
            });
            db.teams.push(t.clone());
            db.teams.sort_by_key(|t| t.id);
            Json(t).into_response()
        };
        db.sessions.retain(|_, s| !affected.contains(&s.id));
        self.commit(db)?;
        for id in affected {
            self.clear_uploads(id);
        }
        Ok(response)
    }
    pub fn signup(&mut self, r: &Request) -> Result<Response> {
        if self.db.settings["signup"] != true {
            return Err(Error(Code::METHOD_NOT_ALLOWED));
        }
        let input = r.json()?;
        self.provision(
            field(&input, "username")?,
            field(&input, "password")?,
            false,
            None,
        )?;
        ok()
    }
    fn create_user(&mut self, body: Value, admin: &User) -> Result<Response> {
        if body["what"] != "user" {
            return Err(BAD);
        }
        if self.db.settings["authMethod"] == "json"
            && !verify(field(&body, "current_password")?, &admin.password)
        {
            return Err(BAD);
        }
        if body["which"].as_array().is_some_and(|v| !v.is_empty())
            || body["data"]["id"].as_u64().unwrap_or_default() != 0
        {
            return Err(BAD);
        }
        let mut db = self.db.clone();
        let mut data = body["data"].clone();
        if !data.is_object() {
            return Err(BAD);
        }
        if data["scope"].is_null() {
            data["scope"] = json!("");
        }
        if data["perm"].is_null() {
            data["perm"] = json!(Permissions::default());
        }
        data["id"] = json!(db.next_user);
        let mut user: User = serde_json::from_value(data).map_err(|_| BAD)?;
        if user.perm.share && !user.perm.download {
            return Err(BAD);
        }
        if db.users.iter().any(|u| u.username == user.username) {
            return Err(CONFLICT);
        }
        db.next_user += 1;
        user.password = hash_password(&db, &user.password)?;
        if user.scope.is_empty() && db.settings["createUserDir"] == true {
            if user.username.contains(['/', '\\']) || matches!(user.username.as_str(), "." | "..") {
                return Err(BAD);
            }
            user.scope = format!(
                "{}/{}",
                field(&db.settings, "userHomeBasePath")?,
                user.username
            );
        }
        let home = files::resolve(&self.root, &user.scope)?;
        let location = format!("/settings/users/{}", user.id);
        db.users.push(user);
        db.validate().map_err(|_| BAD)?;
        fs::create_dir_all(home)?;
        self.commit(db)?;
        Ok((Code::CREATED, [("location", location)]).into_response())
    }
    fn change_user(&mut self, r: &Request, actor: &User, id: u64) -> Result<Response> {
        let body = r.json()?;
        let mut db = self.db.clone();
        let pos = db.users.iter().position(|u| u.id == id).ok_or(MISSING)?;
        let deleting = r.method == Method::DELETE;
        if !deleting
            && (body["what"] != "user"
                || !body["data"].is_object()
                || !(body["which"].is_null()
                    || body["which"]
                        .as_array()
                        .is_some_and(|v| v.iter().all(Value::is_string))))
        {
            return Err(BAD);
        }
        let fields = body["which"]
            .as_array()
            .map(Vec::as_slice)
            .unwrap_or_default();
        let selected = |k: &str| {
            fields
                .iter()
                .any(|f| f.as_str().is_some_and(|v| v.eq_ignore_ascii_case(k)))
        };
        let all = fields.is_empty() || selected("all");
        let protected = [
            "username",
            "scope",
            "lockPassword",
            "perm",
            "commands",
            "rules",
        ];
        let sensitive =
            all || deleting || selected("password") || protected.iter().any(|k| selected(k));
        if sensitive
            && self.db.settings["authMethod"] == "json"
            && !verify(field(&body, "current_password")?, &actor.password)
        {
            return Err(BAD);
        }
        let mut revoke = deleting;
        if deleting {
            require(
                !db.users[pos].perm.admin || db.users.iter().any(|u| u.id != id && u.perm.admin),
            )?;
            db.users.remove(pos);
            db.shares.retain(|l| l.user != id);
            for t in &mut db.teams {
                t.members.retain(|m| m.user != id);
            }
        } else {
            let input = &body["data"];
            if input["id"] != id {
                return Err(BAD);
            }
            let mut data = json!(db.users[pos]);
            for k in protected {
                if all || selected(k) {
                    require(actor.perm.admin)?;
                    if let Some(v) = input.get(k) {
                        data[k] = v.clone();
                    }
                }
            }
            for k in [
                "locale",
                "viewMode",
                "sorting",
                "singleClick",
                "redirectAfterCopyMove",
                "hideDotfiles",
                "dateFormat",
                "aceEditorTheme",
            ] {
                if (all || selected(k))
                    && let Some(v) = input.get(k)
                {
                    data[k] = v.clone();
                }
            }
            if selected("password")
                || (all && input["password"].as_str().is_some_and(|s| !s.is_empty()))
            {
                require(actor.perm.admin || !actor.lock_password)?;
                data["password"] = json!(hash_password(&db, field(input, "password")?)?);
            }
            let next: User = serde_json::from_value(data).map_err(|_| BAD)?;
            if next.perm.share && !next.perm.download {
                return Err(BAD);
            }
            files::resolve(&self.root, &next.scope)?;
            if db
                .users
                .iter()
                .any(|u| u.id != id && u.username == next.username)
            {
                return Err(CONFLICT);
            }
            let old = json!(db.users[pos]);
            let updated = json!(next);
            revoke = protected
                .into_iter()
                .chain(["password"])
                .any(|k| old[k] != updated[k]);
            db.users[pos] = next;
        }
        if revoke {
            db.sessions.retain(|_, s| s.id != id);
        } else {
            let updated = now();
            for session in db
                .sessions
                .values_mut()
                .filter(|s| s.id == id && s.issued < updated)
            {
                session.profile_updated = true;
            }
        }
        self.commit(db)?;
        if revoke {
            self.clear_uploads(id);
        }
        ok()
    }
}
