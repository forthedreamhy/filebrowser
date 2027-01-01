// Convert the cues supported by the Go backend's WebVTT writer.
use super::*;
use regex::Regex;
use std::{fmt::Write, sync::LazyLock};

fn timestamp(s: &str, srt: bool) -> Result<String> {
    let s = s.trim();
    let (clock, ms) = match s.rsplit_once(['.', ',', ':']) {
        Some((left, fraction))
            if s.contains('.') || (srt && (s.contains(',') || s.matches(':').count() == 3)) =>
        {
            let f = fraction.trim();
            if f.len() > 3 || f.is_empty() || !f.bytes().all(|c| c.is_ascii_digit()) {
                return Err(SERVER);
            }
            (left, format!("{f:0<3}"))
        }
        _ => (s, String::from("000")),
    };
    let fields: Vec<_> = clock.split(':').collect();
    let (h, m, s) = match fields.as_slice() {
        [m, s] => ("0", *m, *s),
        [h, m, s] => (*h, *m, *s),
        _ => return Err(SERVER),
    };
    let number = |v: &str| v.trim().parse::<u32>().map(u64::from).map_err(|_| SERVER);
    let total = number(h)? * 3600 + number(m)? * 60 + number(s)?;
    Ok(format!(
        "{:02}:{:02}:{:02}.{ms}",
        total / 3600,
        (total / 60) % 60,
        total % 60
    ))
}

fn escape(text: &str) -> String {
    text.replace('&', "&amp;")
        .replace('<', "&lt;")
        .replace('\u{a0}', "&nbsp;")
}

#[derive(Clone, Copy, Default)]
struct Style {
    bold: bool,
    italic: bool,
    underline: bool,
    color: Option<&'static str>,
}
impl Style {
    fn update(&mut self, tag: &str) {
        static COLOR: LazyLock<Regex> =
            LazyLock::new(|| Regex::new(r#"(?i)\scolor\s*=\s*["']?#?([a-z0-9]+)"#).unwrap());
        let enabled = !tag.starts_with("</");
        let name = tag[1..tag.len() - 1]
            .trim_start_matches('/')
            .split_whitespace()
            .next()
            .unwrap_or_default();
        match name.to_ascii_lowercase().as_str() {
            "b" => self.bold = enabled,
            "i" => self.italic = enabled,
            "u" => self.underline = enabled,
            "font" if !enabled => self.color = None,
            "font" => {
                self.color =
                    COLOR
                        .captures(tag)
                        .and_then(|c| match c[1].to_ascii_lowercase().as_str() {
                            "ff0000" | "red" => Some("red"),
                            "ffff00" | "yellow" => Some("yellow"),
                            "00ff00" => Some("lime"),
                            "00ffff" | "cyan" => Some("cyan"),
                            "ff00ff" | "magenta" => Some("magenta"),
                            _ => None,
                        })
            }
            _ => (),
        }
    }
    fn tags(&self) -> Vec<&'static str> {
        [(self.bold, "b"), (self.italic, "i"), (self.underline, "u")]
            .into_iter()
            .filter_map(|(on, tag)| on.then_some(tag))
            .collect()
    }
    fn line(&mut self, text: &str) -> String {
        static TAG: LazyLock<Regex> =
            LazyLock::new(|| Regex::new(r"(?i)</?[a-z][^<>]*>|<!--.*?-->").unwrap());
        let mut pieces = Vec::new();
        let mut end = 0;
        for tag in TAG.find_iter(text) {
            let part = &text[end..tag.start()];
            if !part.trim().is_empty() {
                pieces.push((self.tags(), self.color, part));
            }
            self.update(tag.as_str());
            end = tag.end();
        }
        if !text[end..].trim().is_empty() {
            pieces.push((self.tags(), self.color, &text[end..]));
        }
        let mut output = String::new();
        for (i, (tags, color, part)) in pieces.iter().enumerate() {
            if let Some(c) = color {
                let _ = write!(output, "<c.{c}>");
            }
            for (j, tag) in tags.iter().enumerate() {
                if i == 0 || pieces[i - 1].0.get(j) != Some(tag) {
                    let _ = write!(output, "<{tag}>");
                }
            }
            let decoded = part
                .replace("&lt;", "<")
                .replace("&nbsp;", "\u{a0}")
                .replace("&amp;", "&");
            output.push_str(&escape(&decoded));
            for (j, tag) in tags.iter().enumerate().rev() {
                if pieces.get(i + 1).and_then(|v| v.0.get(j)) != Some(tag) {
                    let _ = write!(output, "</{tag}>");
                }
            }
            if color.is_some() {
                output.push_str("</c>");
            }
        }
        output
    }
}

fn srt(input: &str, out: &mut String) -> Result<usize> {
    static BR: LazyLock<Regex> =
        LazyLock::new(|| Regex::new(r"(?i)<br(?:\s+[^>]*)?\s*/?>").unwrap());
    let normalized = BR.replace_all(input, "\n");
    let mut lines = normalized.lines().map(str::trim).peekable();
    let mut count = 0;
    let mut style = Style::default();
    while let Some(line) = lines.next() {
        if let Some((from, to)) = line.split_once("-->") {
            let start = timestamp(from, true)?;
            let end = timestamp(to.split_whitespace().next().ok_or(SERVER)?, true)?;
            count += 1;
            style = Style::default();
            while out.ends_with("\n\n") {
                out.pop();
            }
            let _ = writeln!(out, "\n{count}\n{start} --> {end}");
        } else if count > 0
            && !lines
                .peek()
                .is_some_and(|s| s.contains("-->") && !line.is_empty())
        {
            let body = style.line(line);
            if line.is_empty() || !body.is_empty() {
                let _ = writeln!(out, "{body}");
            }
        }
    }
    Ok(count)
}

fn ass(input: &str, out: &mut String) -> Result<usize> {
    static EFFECT: LazyLock<Regex> = LazyLock::new(|| Regex::new(r"\{[^{]+\}").unwrap());
    let mut fields = Vec::new();
    let mut events = false;
    let mut count = 0;
    for line in input.lines().map(str::trim) {
        if line.starts_with('[') && line.ends_with(']') {
            events = line.eq_ignore_ascii_case("[events]");
            fields.clear();
            continue;
        }
        if !events || line.starts_with(';') {
            continue;
        }
        let Some((kind, row)) = line.split_once(':') else {
            continue;
        };
        let row = row.trim();
        if kind.trim() == "Format" {
            fields = row.split(',').map(str::trim).collect();
            continue;
        }
        if fields.is_empty() {
            return Err(SERVER);
        }
        let mut start = "0:00:00";
        let mut end = "0:00:00";
        let mut voice = "";
        let mut text = "";
        let mut values = row.splitn(fields.len(), ',');
        for &field in &fields {
            let value = values.next().ok_or(SERVER)?;
            match field {
                "Start" => start = value,
                "End" => end = value,
                "Name" => voice = value,
                "Text" => text = value,
                "Layer" | "MarginL" | "MarginR" | "MarginV" => {
                    value.parse::<i64>().map_err(|_| SERVER)?;
                }
                _ => (),
            }
        }
        let (from, to) = (timestamp(start, false)?, timestamp(end, false)?);
        if kind.trim() != "Dialogue" {
            continue;
        }
        count += 1;
        let _ = writeln!(out, "\n{count}\n{from} --> {to}");
        let voice = escape(voice);
        for line in text.replace("\\N", "\\n").split("\\n") {
            if !voice.is_empty() {
                let _ = write!(out, "<v {voice}>");
            }
            let _ = writeln!(out, "{}", escape(&EFFECT.replace_all(line.trim(), "")));
            // A repeated speaker prefix must not amplify a small input indefinitely.
            if out.len() > 32 << 20 {
                return Err(SERVER);
            }
        }
    }
    Ok(count)
}

pub fn convert(data: &[u8], is_srt: bool) -> Result<Vec<u8>> {
    let input = std::str::from_utf8(data)
        .map_err(|_| SERVER)?
        .trim_start_matches('\u{feff}')
        .replace("\r\n", "\n")
        .replace('\r', "\n");
    let mut output = String::from("WEBVTT\n");
    let count = if is_srt {
        srt(&input, &mut output)?
    } else {
        ass(&input, &mut output)?
    };
    if count == 0 {
        return Err(SERVER);
    }
    Ok(output.into_bytes())
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn nested_styles_across_lines() {
        let data = b"9\n00:01.2 --> 00:02.04\n<b>One <i>two</i><br>three</b>";
        assert_eq!(
            convert(data, true).unwrap(),
            b"WEBVTT\n\n1\n00:00:01.200 --> 00:00:02.040\n<b>One <i>two</i></b>\n<b>three</b>\n"
        );
    }
    #[test]
    fn invalid_cues() {
        assert!(convert(b"1\nbad --> end", true).is_err());
        assert!(convert(b"[Events]\nDialogue: invalid", false).is_err());
    }
}
