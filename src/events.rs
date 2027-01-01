use super::*;
use axum::extract::{
    OriginalUri,
    ws::{Message, WebSocket, WebSocketUpgrade},
};
use std::{
    process::{Command, Stdio},
    time::Duration,
};
use tokio::io::{AsyncBufReadExt, BufReader};

pub fn authenticate(config: &Value, name: &str, password: &str) -> Result<HashMap<String, String>> {
    let args = shell_words::split(config["command"].as_str().ok_or(SERVER)?).map_err(|_| SERVER)?;
    let out = Command::new(args.first().ok_or(SERVER)?)
        .args(&args[1..])
        .env("USERNAME", name)
        .env("PASSWORD", password)
        .stdin(Stdio::null())
        .output()?;
    require(out.status.success())?;
    Ok(String::from_utf8(out.stdout)
        .map_err(|_| SERVER)?
        .lines()
        .filter_map(|l| l.split_once('='))
        .map(|(k, v)| (k.trim().to_owned(), v.trim().to_owned()))
        .collect())
}

impl App {
    pub fn hook(
        &self,
        user: &User,
        trigger: &str,
        path: &Path,
        destination: Option<&Path>,
    ) -> Result<()> {
        if !self.runtime.exec || self.db.settings["teamIsolation"] == true {
            return Ok(());
        }
        let settings = &self.db.settings;
        let Some(commands) = settings["commands"][trigger].as_array() else {
            return Ok(());
        };
        let scope = files::resolve(&self.root, &user.scope)?;
        let vars = [
            ("FILE", path.to_str().ok_or(BAD)?),
            ("SCOPE", &user.scope),
            ("TRIGGER", trigger),
            ("USERNAME", &user.username),
            (
                "DESTINATION",
                destination.unwrap_or(&scope).to_str().ok_or(BAD)?,
            ),
        ];
        let shell = settings["shell"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(Value::as_str)
            .collect::<Vec<_>>();
        let expand =
            regex::Regex::new(r"\$\{?(FILE|SCOPE|TRIGGER|USERNAME|DESTINATION)\b\}?").unwrap();
        for cmd in commands {
            let raw = cmd.as_str().ok_or(SERVER)?.trim();
            let background = raw.ends_with('&');
            let raw = raw.strip_suffix('&').unwrap_or(raw).trim();
            let mut command = if let Some(program) = shell.first().filter(|s| !s.is_empty()) {
                let mut c = Command::new(program);
                c.args(&shell[1..]).arg(raw);
                c
            } else {
                let words = shell_words::split(raw).map_err(|_| SERVER)?;
                let mut c = Command::new(words.first().ok_or(SERVER)?);
                for arg in &words[1..] {
                    c.arg(
                        expand
                            .replace_all(arg, |cap: &regex::Captures| {
                                vars.iter()
                                    .find(|(k, _)| *k == &cap[1])
                                    .unwrap()
                                    .1
                                    .to_owned()
                            })
                            .as_ref(),
                    );
                }
                c
            };
            let mut child = command.envs(vars).stdin(Stdio::null()).spawn()?;
            if background {
                std::thread::spawn(move || {
                    let _ = child.wait();
                });
            } else if !child.wait()?.success() {
                return Err(SERVER);
            }
        }
        Ok(())
    }
}

// Keep shell syntax separate from argument values. Only the locally configured
// shell receives a generated pipeline of positional parameters.
#[derive(Default, Debug)]
struct Pipeline {
    stages: Vec<Vec<String>>,
    input: Option<String>,
    output: Option<(String, bool)>,
}

impl Pipeline {
    fn parse(raw: &str, shell: bool) -> std::result::Result<Self, &'static str> {
        let mut plan = Self::default();
        let mut words = Vec::new();
        let mut word = String::new();
        let mut quoted = None;
        let mut active = false;
        let mut chars = raw.trim().chars().peekable();
        let mut redirect = None;
        const INVALID: &str = "Command not allowed.";
        while let Some(c) = chars.next() {
            if quoted == Some(c) {
                quoted = None;
            } else if c == '\\' && quoted != Some('\'') {
                let escaped = chars
                    .next()
                    .ok_or("error parsing command: EOF found after escape character")?;
                if shell
                    && quoted == Some('"')
                    && !matches!(escaped, '$' | '"' | '\\' | '\n' | '\x60')
                {
                    word.push('\\');
                }
                word.push(escaped);
                active = true;
            } else if quoted.is_some() {
                word.push(c);
            } else if c == '\'' || c == '"' {
                quoted = Some(c);
                active = true;
            } else if c.is_whitespace() || (shell && matches!(c, '|' | '>' | '<')) {
                if active {
                    let value = std::mem::take(&mut word);
                    match redirect.take() {
                        Some("<") => plan.input = Some(value),
                        Some(op) => plan.output = Some((value, op == ">>")),
                        None => words.push(value),
                    }
                    active = false;
                }
                if c.is_whitespace() {
                    continue;
                }
                if redirect.is_some() {
                    return Err(INVALID);
                }
                match c {
                    '|' if !words.is_empty() && plan.output.is_none() && plan.stages.len() < 31 => {
                        plan.stages.push(std::mem::take(&mut words));
                    }
                    '>' if plan.output.is_none() => {
                        redirect = Some(if chars.next_if_eq(&'>').is_some() {
                            ">>"
                        } else {
                            ">"
                        })
                    }
                    '<' if plan.stages.is_empty() && plan.input.is_none() => redirect = Some("<"),
                    _ => return Err(INVALID),
                }
            } else if c == '#' && !active {
                break;
            } else {
                active = true;
                word.push(c);
            }
        }
        if quoted.is_some() {
            return Err("error parsing command: EOF found when expecting closing quote.");
        }
        if active {
            match redirect.take() {
                Some("<") => plan.input = Some(word),
                Some(op) => plan.output = Some((word, op == ">>")),
                None => words.push(word),
            }
        }
        if words.is_empty() || redirect.is_some() {
            return Err(INVALID);
        }
        plan.stages.push(words);
        Ok(plan)
    }

    fn command(&self, shell: &[&str], allowed: &[Value]) -> Result<tokio::process::Command> {
        require(
            self.stages
                .iter()
                .all(|args| allowed.iter().any(|name| name.as_str() == Some(&args[0]))),
        )?;
        if shell.is_empty() {
            let args = &self.stages[0];
            let mut cmd = tokio::process::Command::new(&args[0]);
            cmd.args(&args[1..]);
            return Ok(cmd);
        }
        let mut n = 0;
        let script = self
            .stages
            .iter()
            .map(|stage| {
                stage
                    .iter()
                    .map(|_| {
                        n += 1;
                        format!("\"${{{n}}}\"")
                    })
                    .collect::<Vec<_>>()
                    .join(" ")
            })
            .collect::<Vec<_>>()
            .join(" | ");
        let mut cmd = tokio::process::Command::new(shell[0]);
        cmd.args(&shell[1..])
            .arg(script)
            .arg("filebrowser")
            .args(self.stages.iter().flatten());
        Ok(cmd)
    }
    fn streams(
        &self,
        tree: &files::Tree,
        dir: &str,
        cmd: &mut tokio::process::Command,
    ) -> Result<()> {
        let relative = |name: &str| {
            require(!Path::new(name).is_absolute())?;
            clean(&format!("{dir}/{name}")).map_err(|_| DENIED)
        };
        if let Some(input) = &self.input {
            require(tree.user.perm.download)?;
            let file = tree.path(&relative(input)?)?;
            require(file.is_file())?;
            cmd.stdin(File::open(file)?);
        } else {
            cmd.stdin(Stdio::null());
        }
        if let Some((output, append)) = &self.output {
            let file = tree.upload_target(&relative(output)?, true)?;
            let mut opts = File::options();
            opts.write(true).append(*append).truncate(!append);
            if !file.exists() {
                opts.create_new(true);
            }
            cmd.stdout(opts.open(file)?);
        } else {
            cmd.stdout(Stdio::piped());
        }
        Ok(())
    }
}

pub async fn websocket(
    State(state): State<Shared>,
    OriginalUri(uri): OriginalUri,
    headers: HeaderMap,
    ws: WebSocketUpgrade,
) -> Result<Response> {
    let origin = headers.get("origin").and_then(|v| v.to_str().ok());
    if let Some(origin) = origin {
        let origin = origin.parse::<axum::http::Uri>().map_err(|_| DENIED)?;
        require(
            origin.authority().map(|v| v.as_str())
                == headers.get("host").and_then(|v| v.to_str().ok()),
        )?;
    }
    let req = Request {
        tus_path: None,
        method: Method::GET,
        route: "command".into(),
        headers,
        body: Bytes::new(),
        staged: None,
        chunk: None,
        cancel: Default::default(),
        search_slot: None,
        query: HashMap::new(),
    };
    let handshake = state.clone();
    let (req, dir) = tokio::task::spawn_blocking(move || {
        let mut app = handshake.blocking_write();
        let _guard = app.refresh()?;
        app.session(&req)?;
        let dir = decode(
            uri.path()
                .strip_prefix(&format!("{}/api/command", app.base_url))
                .ok_or(BAD)?,
        )?;
        Ok::<_, Error>((req, dir))
    })
    .await
    .map_err(|_| SERVER)??;
    Ok(ws
        .max_message_size(65536)
        .on_upgrade(move |mut socket| async move {
            let result =
                tokio::time::timeout(Duration::from_secs(300), run(&mut socket, state, req, dir))
                    .await;
            if !matches!(result, Ok(Ok(()))) {
                let _ = socket
                    .send(Message::Text("Command not allowed.".into()))
                    .await;
            }
            let _ = socket.send(Message::Close(None)).await;
        }))
}

async fn run(socket: &mut WebSocket, state: Shared, req: Request, dir: String) -> Result<()> {
    let raw = loop {
        match socket.recv().await {
            Some(Ok(Message::Text(text))) if !text.trim().is_empty() => break text.to_string(),
            Some(Ok(Message::Binary(data))) => {
                let text = String::from_utf8(data.to_vec()).map_err(|_| BAD)?;
                if !text.trim().is_empty() {
                    break text;
                }
            }
            Some(Ok(Message::Close(_))) | None | Some(Err(_)) => return Ok(()),
            _ => continue,
        }
    };
    let prepared = tokio::task::spawn_blocking(move || {
        let mut app = state.blocking_write();
        let _guard = app.refresh()?;
        let session = app.session(&req)?;
        let user = app.effective(session.id, session.team)?;
        require(app.runtime.exec && app.db.settings["teamIsolation"] != true && user.perm.execute)?;
        let allowed = user
            .profile
            .get("commands")
            .and_then(Value::as_array)
            .ok_or(DENIED)?;
        let mut shell = app.db.settings["shell"]
            .as_array()
            .into_iter()
            .flatten()
            .filter_map(Value::as_str)
            .collect::<Vec<_>>();
        if shell.first() == Some(&"") {
            shell.clear();
        }
        let plan = match Pipeline::parse(&raw, !shell.is_empty()) {
            Ok(plan) => plan,
            Err(reason) => return Ok(Err(reason)),
        };
        let tree = files::Tree::new(&app, &user, "/")?;
        let cwd = tree.path(&dir)?;
        require(cwd.is_dir())?;
        let mut cmd = plan.command(&shell, allowed)?;
        plan.streams(&tree, &dir, &mut cmd)?;
        cmd.current_dir(cwd)
            .kill_on_drop(true)
            .stderr(Stdio::piped());
        Ok::<_, Error>(Ok(cmd.spawn()?))
    })
    .await
    .map_err(|_| SERVER)??;
    let mut child = match prepared {
        Ok(child) => child,
        Err(reason) => {
            socket
                .send(Message::Text(reason.into()))
                .await
                .map_err(|_| SERVER)?;
            return Ok(());
        }
    };
    let mut stdout = child.stdout.take().map(|s| BufReader::new(s).lines());
    let mut stderr = BufReader::new(child.stderr.take().ok_or(SERVER)?).lines();
    let (mut out, mut err) = (stdout.is_some(), true);
    while out || err {
        let line = tokio::select! {
            line=async {stdout.as_mut().unwrap().next_line().await},if out=>{let line=line?;out=line.is_some();line}
            line=stderr.next_line(),if err=>{let line=line?;err=line.is_some();line}
            _=socket.recv()=>return Ok(()),
        };
        if let Some(text) = line {
            socket
                .send(Message::Text(text.into()))
                .await
                .map_err(|_| SERVER)?;
        }
    }
    child.wait().await?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn pipeline_checks_every_program() {
        let plan = Pipeline::parse("echo hello | tr a-z A-Z", true).unwrap();
        assert!(plan.command(&["/bin/sh", "-c"], &[json!("echo")]).is_err());
        assert!(
            plan.command(&["/bin/sh", "-c"], &[json!("echo"), json!("tr")])
                .is_ok()
        );
    }
    #[test]
    fn quoted_operators_are_arguments() {
        let plan = Pipeline::parse(r#"echo 'a > b' "| c" > 'two words.txt'"#, true).unwrap();
        assert_eq!(plan.stages[0], ["echo", "a > b", "| c"]);
        assert_eq!(plan.output, Some(("two words.txt".into(), false)));
    }
}
