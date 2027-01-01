//go:build ignore

// Generate a disposable Storm database for the Rust migration integration test.
package main

import (
	"github.com/asdine/storm/v3"
	"github.com/filebrowser/filebrowser/v2/files"
	"github.com/filebrowser/filebrowser/v2/rules"
	"github.com/filebrowser/filebrowser/v2/settings"
	"github.com/filebrowser/filebrowser/v2/share"
	"github.com/filebrowser/filebrowser/v2/storage"
	"github.com/filebrowser/filebrowser/v2/storage/bolt"
	"github.com/filebrowser/filebrowser/v2/users"
	"os"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}
func main() {
	path := os.Args[1]
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		panic("fixture path must be new")
	}
	db, err := storm.Open(path)
	check(err)
	defer db.Close()
	_, err = bolt.NewStorage(db)
	check(err)
	check(db.Set("config", "auther", map[string]interface{}{}))
	key, err := settings.GenerateKey()
	check(err)
	variant := ""
	if len(os.Args) > 2 {
		variant = os.Args[2]
	}
	saved := variant == "saved" || variant == "override"
	check(db.Set("config", "server", &settings.Server{EnableExec: saved, FollowExternalSymlinks: saved, Root: ".", Address: "127.0.0.1", Port: "8080", EnableThumbnails: true, ResizePreview: true, TypeDetectionByHeader: true, ImageResolutionCal: true}))
	var hooks map[string][]string
	if variant != "" {
		hooks = map[string][]string{"after_upload": {`touch "$FILE.$TRIGGER"`}}
	}
	isolated := variant == "" || variant == "isolated" || variant == "workflow"
	var shell []string
	if variant == "shell" {
		shell = []string{"/bin/sh", "-c"}
	}
	check(db.Set("config", "settings", &settings.Settings{Key: key, Shell: shell, Commands: hooks, FileMode: 0640, DirMode: 0750, AuthMethod: "json", TeamIsolation: isolated, MinimumPasswordLength: 12, Rules: []rules.Rule{{Path: "/private", Allow: false}}}))
	password, err := users.HashPwd("Example-For-Fixture")
	check(err)
	for id, name := range []string{"admin", "member", "readonly"} {
		u := users.User{Username: name, Password: password, Scope: "/" + name, Locale: "zh-cn", ViewMode: "list", Sorting: files.Sorting{By: "name", Asc: true}, Perm: users.Permissions{Admin: id == 0, Create: true, Modify: true, Delete: true, Rename: true, Download: true, Share: true}}
		if variant != "" && name == "member" {
			u.Perm.Execute = true
			u.Commands = []string{"echo", "printf", "pwd", "tr", "cat"}
		}
		if id == 0 {
			u.Scope = "/"
		} else {
			u.Rules = []rules.Rule{{Path: "/hidden", Allow: false}}
		}
		check(db.Save(&u))
	}
	if isolated {
		// Exercise Storm's real counter, including an ID deleted before the backup.
		for n := 1; n < 7; n++ {
			t := &storage.Team{Name: "Removed", Scope: "/gone"}
			check(db.Save(t))
			check(db.DeleteStruct(t))
		}
		check(db.Save(&storage.Team{Name: "Team", Scope: "/team", Members: []storage.TeamMember{{UserID: 2}, {UserID: 3, ReadOnly: true}}}))
		if variant == "workflow" {
			t := &storage.Team{Name: "Removed", Scope: "/gone"}
			check(db.Save(t))
			check(db.DeleteStruct(t))
		}
		check(db.Save(&share.Link{Hash: "old", Path: "/shared.txt", OwnerScope: "/team", UserID: 2, TeamID: 7, PasswordHash: password, Token: "fixture-token"}))
	}
	check(db.Save(&share.Link{Hash: "legacy", Path: "/note.txt", UserID: 2}))
	check(db.Save(&share.Link{Hash: "expired", Path: "/note.txt", UserID: 2, Expire: 1}))
}
