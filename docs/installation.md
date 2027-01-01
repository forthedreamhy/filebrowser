# Installing File Browser HY

For the current Rust checkout follow [Build from source](../README.md#build-from-source) or [Docker deployment](deployment.md). For a published Rust release, verify the downloaded archive against its SHA256SUMS and extract into a new directory. Keep `frontend/dist` beside the executable. Do not mix assets from different releases.

## Fresh installation

On Linux, start in the extracted directory with a private state directory and a separate file root.

```sh
umask 077
mkdir -p state files
./filebrowser-hy -d state/hy.json -r files -a 127.0.0.1 -p 8080
```

On Windows x64, run these commands in PowerShell after extracting the ZIP.

```powershell
New-Item -ItemType Directory -Path state,files
.\filebrowser-hy.exe -d state\hy.json -r files -a 127.0.0.1 -p 8080
```

Sign in as `admin` at [localhost](http://127.0.0.1:8080) with the generated password printed at first boot. Change it and protect the state directory. For later starts, insert `serve` before `-r` to require an existing database.

## Upgrading from Go

1. Stop all Go instances. Back up the BoltDB database, configuration and file tree together. Preserve the originals. Use a writable copy of the files for rehearsal.
2. On Linux or WSL, run the Linux executable on a trusted, stopped database backup. The converter requires a new destination. It imports accounts, password hashes, teams, permissions, shares and settings. Existing sessions and unfinished uploads expire. It leaves user files in place.
3. Review the converted paths, authentication method and server settings before starting. The following example uses local accounts and HTTP. Replace the sample paths with staging paths.

```sh
umask 077
mkdir -p state
./filebrowser-hy -d state/hy.json migrate /backup/filebrowser.db
./filebrowser-hy -d state/hy.json users ls
./filebrowser-hy -d state/hy.json config cat
./filebrowser-hy -d state/hy.json serve -r /staging/files --listen 127.0.0.1:8080 \
  --disableExec=true --followExternalSymlinks=false
```

4. Verify login, team access, read-only permissions, share URLs and uploads. Keep the public hostname and URL prefix to preserve existing links. For Windows, transfer the new state directory offline and specify the Windows file root. Unix sockets, directory sync and shared Redis uploads require Linux or WSL.
5. Repeat the conversion from the final stopped snapshot for cutover. Keep only one deployment writing to the files. To roll back, stop Rust, save subsequent changes separately and restore the matching Go database, files and configuration. Changes to the Rust database do not propagate back to Go.

See [migration and recovery in Chinese](rust.zh-CN.md) and the [CLI reference](cli/filebrowser.md).
