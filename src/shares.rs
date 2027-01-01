use super::*;
use base64::{Engine, engine::general_purpose::URL_SAFE_NO_PAD};
use files::Tree;
fn identifier<const N: usize>() -> String {
    use rand::RngCore;
    let mut buf = [0u8; N];
    rand::rng().fill_bytes(&mut buf);
    URL_SAFE_NO_PAD.encode(buf)
}

use store::Share;
use subtle::ConstantTimeEq;

impl App {
    pub fn public(&self, r: &Request, tail: &str) -> Result<Response> {
        let (action, rest) = tail.split_once('/').ok_or(MISSING)?;
        let (hash, sub) = rest.split_once('/').unwrap_or((rest, ""));
        let share = self
            .db
            .shares
            .iter()
            .find(|l| l.hash == hash && (l.expire == 0 || l.expire > now()))
            .ok_or(MISSING)?;
        if !share.password_hash.is_empty()
            && !bool::from(share.token.as_bytes().ct_eq(r.param("token").as_bytes()))
        {
            let password = decode(&r.header("x-share-password").replace('+', " "))?;
            if password.is_empty()
                || !bcrypt::verify(password, &share.password_hash).unwrap_or(false)
            {
                return Err(LOGIN);
            }
        }
        let owner = self.effective(share.user, share.team)?;
        require(owner.perm.share && owner.perm.download && owner.scope == share.scope)?;
        let tree = Tree::new(self, &owner, &share.path)?;
        let path = if tree.root.is_file() {
            "/".to_owned()
        } else {
            clean(sub).map_err(|_| BAD)?
        };
        match action {
            "share" => tree.resource(r, &path, Some(&share.token)),
            "dl" => tree.download(r, &path),
            _ => Err(MISSING),
        }
    }

    pub fn shares(
        &mut self,
        r: &Request,
        s: &Session,
        user: &User,
        path: &str,
    ) -> Result<Response> {
        require(user.perm.share && user.perm.download)?;
        let can_manage = |l: &Share| {
            user.perm.admin || (l.user == s.id && l.team == s.team && l.scope == user.scope)
        };
        match r.method {
            Method::GET => {
                let mut links = self
                    .db
                    .shares
                    .iter()
                    .filter(|l| can_manage(l) && (l.expire == 0 || l.expire > now()))
                    .filter(|l| {
                        r.route == "shares"
                            || ((l.team != 0
                                || self
                                    .db
                                    .users
                                    .iter()
                                    .any(|u| u.id == l.user && l.scope == u.scope))
                                && self
                                    .root
                                    .join(l.scope.trim_start_matches('/'))
                                    .join(l.path.trim_start_matches('/'))
                                    == self
                                        .root
                                        .join(user.scope.trim_start_matches('/'))
                                        .join(path.trim_start_matches('/')))
                    })
                    .map(Share::public)
                    .collect::<Vec<_>>();
                if r.route == "shares" {
                    links.sort_by_key(|l| (l["userID"].as_u64(), l["expire"].as_i64()));
                }
                json_response(links)
            }
            Method::POST if r.route.starts_with("share/") => {
                let tree = Tree::new(self, user, "/")?;
                tree.path(path)?.metadata()?;
                let body = r.json()?;
                if !body.is_object()
                    || ["password", "expires", "unit"]
                        .iter()
                        .any(|key| !body[*key].is_null() && !body[*key].is_string())
                {
                    return Err(BAD);
                }
                let password = body["password"].as_str().unwrap_or("");
                if password.len() > 72 {
                    return Err(BAD);
                }
                let expire = match body["expires"].as_str().unwrap_or("") {
                    "" => 0,
                    value => {
                        let factor = match body["unit"].as_str() {
                            Some("days") => 86400,
                            Some("minutes") => 60,
                            Some("seconds") => 1,
                            _ => 3600,
                        };
                        value
                            .parse::<i64>()
                            .ok()
                            .and_then(|v| v.checked_mul(factor))
                            .and_then(|v| now().checked_add(v))
                            .filter(|v| *v != 0)
                            .ok_or(SERVER)?
                    }
                };
                let link = Share {
                    user: s.id,
                    team: s.team,
                    scope: user.scope.clone(),
                    path: path.into(),
                    expire,
                    hash: identifier::<18>(),
                    password_hash: if password.is_empty() {
                        String::new()
                    } else {
                        bcrypt::hash(password, 10).map_err(|_| SERVER)?
                    },
                    token: if password.is_empty() {
                        String::new()
                    } else {
                        identifier::<96>()
                    },
                };
                let response = link.public();
                let mut db = self.db.clone();
                db.shares.push(link);
                self.commit(db)?;
                json_response(response)
            }
            Method::DELETE if path == "/" => Err(BAD),
            Method::DELETE => {
                let mut db = self.db.clone();
                let pos = db
                    .shares
                    .iter()
                    .position(|l| l.hash == path[1..])
                    .ok_or(MISSING)?;
                require(can_manage(&db.shares[pos]))?;
                db.shares.remove(pos);
                self.commit(db)?;
                ok()
            }
            _ => Err(BAD),
        }
    }
}
