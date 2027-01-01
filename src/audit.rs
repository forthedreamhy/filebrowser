use super::*;
use std::io::Write;

pub fn record(app: &App, r: &Request, peer: &str, user: Option<&Session>, out: &Result<Response>) {
    let status = out
        .as_ref()
        .map(|v| v.status())
        .unwrap_or_else(|e| e.0)
        .as_u16();
    let result = match status {
        202 | 401 | 403 => "denied",
        400.. => "failure",
        _ => "success",
    };
    let (area, tail) = r.route.split_once('/').unwrap_or((&r.route, ""));
    let event = match (area, r.method.as_str()) {
        ("login" | "logout" | "signup", _) => area,
        ("renew", _) if result != "success" => "session.renew",
        ("teams", "POST") if tail.ends_with("/switch") => "team.switch",
        ("teams", "POST") => "team.create",
        ("teams", "PUT") => "team.update",
        ("teams", "DELETE") => "team.delete",
        ("users", "POST") if tail.ends_with("/revoke") => "session.revoke",
        ("users", "POST") => "user.create",
        ("users", "PUT") => "user.update",
        ("users", "DELETE") => "user.delete",
        ("settings", "PUT") => "settings.update",
        ("public", _) if tail.starts_with("dl/") => "share.download",
        ("public", _) => "share.open",
        ("share", "POST") => "share.create",
        ("share", "DELETE") => "share.delete",
        ("share" | "shares", _) => "share.list",
        ("raw", _) => "file.download",
        ("resources", "POST") if tail.ends_with('/') => "directory.create",
        ("resources", "POST") => "file.upload",
        ("resources", "PUT") => "file.save",
        ("resources", "DELETE") => "file.delete",
        ("resources", "PATCH") if r.param("action") == "copy" => "file.copy",
        ("resources", "PATCH") => "file.rename",
        ("tus", "POST") if r.header("upload-length") == "0" => "upload.complete",
        ("tus", "POST") => "upload.start",
        ("tus", "DELETE") => "upload.cancel",
        ("tus", "PATCH") if result != "success" => "upload.chunk",
        ("tus", "PATCH")
            if out.as_ref().is_ok_and(|v| {
                v.status() == Code::NO_CONTENT
                    && r.chunk.as_ref().is_some_and(|c| r.len() == c.remaining)
            }) =>
        {
            "upload.complete"
        }
        _ if result != "success" => "request.failed",
        _ => return,
    };
    let mut line = json!({"type":"audit","time":chrono::Utc::now().to_rfc3339(),"event":event,"method":r.method.as_str(),"status":status,"result":result,"peer":peer,"actor":"anonymous"});
    if area == "public" {
        if let Some(link) = app
            .db
            .shares
            .iter()
            .find(|l| Some(l.hash.as_str()) == tail.split('/').nth(1))
        {
            line["owner_id"] = json!(link.user);
            if let Some(owner) = app.db.users.iter().find(|u| u.id == link.user) {
                line["owner_username"] = json!(owner.username);
            }
        }
    } else if let Some(s) = user {
        line["actor"] = json!("user");
        line["user_id"] = json!(s.id);
        if let Some(u) = app.db.users.iter().find(|u| u.id == s.id) {
            line["username"] = json!(u.username);
        }
        if s.team != 0 {
            line["team_id"] = json!(s.team);
        }
        if matches!(area, "raw" | "resources" | "tus") || event == "share.create" {
            line["name"] = json!(tail.trim_end_matches('/').rsplit('/').next());
        }
    }
    if matches!(area, "teams" | "users")
        && let Ok(id) = tail.split('/').next().unwrap_or("").parse::<u64>()
    {
        line[if area == "teams" {
            "target_team_id"
        } else {
            "target_user_id"
        }] = json!(id);
    }
    let mut log = app
        .runtime
        .log
        .as_ref()
        .map(|f| Box::new(f) as Box<dyn Write>)
        .unwrap_or_else(|| {
            if app.runtime.stdout {
                Box::new(io::stdout())
            } else {
                Box::new(io::stderr())
            }
        });
    if event == "login" && status == 403 && !peer.is_empty() {
        let _ = writeln!(log, "/api/login: 403 {peer}");
    }
    let _ = log.write_all(format!("{line}\n").as_bytes());
}
