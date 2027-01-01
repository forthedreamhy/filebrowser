//go:build ignore

// Loopback-only guest probe for test-powercut.py.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

const address = "127.0.0.1:8888"

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	http.DefaultClient.Timeout = 30 * time.Second
	for i := 0; i < 300; i++ {
		conn, err := net.DialTimeout("tcp", address, time.Second)
		if err == nil {
			conn.Close()
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	token := ""
	call := func(method, path string, body []byte, want int, headers ...string) []byte {
		req, err := http.NewRequest(method, "http://"+address+"/api/"+path, bytes.NewReader(body))
		check(err)
		req.Header.Set("X-Auth", token)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		check(err)
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		check(err)
		if resp.StatusCode != want {
			panic(fmt.Sprintf("%s %s got %d", method, path, resp.StatusCode))
		}
		return data
	}
	token = string(call("POST", "login", []byte(`{"username":"member","password":"Example-For-Fixture"}`), 200,
		"Content-Type", "application/json"))
	call("GET", "teams/mine", nil, 200)
	data := bytes.Repeat([]byte("persist-0123456789"), 131072)
	if os.Args[1] == "restore" {
		if !bytes.Equal(data, call("GET", "raw/new/dir/confirmed", nil, 200)) {
			panic("acknowledged direct upload lost")
		}
		if !bytes.Equal(data, call("GET", "raw/complete", nil, 200)) {
			panic("acknowledged TUS upload lost")
		}
		var shares []struct{ Path string }
		check(json.Unmarshal(call("GET", "shares", nil, 200), &shares))
		found := false
		for _, link := range shares {
			if link.Path == "/complete" {
				found = true
			}
		}
		if !found {
			panic("acknowledged share missing")
		}
		call("HEAD", "tus/incomplete", nil, 404)
		previous := call("GET", "raw/incomplete", nil, 200)
		intact := string(previous) == "original"
		if os.Args[2] == "rust" && !intact {
			panic("interrupted upload replaced original")
		}
		fmt.Printf("HY_RESTORED files=2 share=true old_intact=%t\n", intact)
		return
	}
	call("POST", "resources/new/dir/confirmed", data, 200)
	call("POST", "resources/incomplete", []byte("original"), 200)
	for _, name := range []string{"complete", "incomplete"} {
		target := "tus/" + name
		if name == "incomplete" {
			target += "?override=true"
		}
		call("POST", target, nil, 201, "Upload-Length", fmt.Sprint(len(data)))
		call("PATCH", "tus/"+name, data[:128], 204, "Upload-Offset", "0", "Content-Type", "application/offset+octet-stream")
		if name == "complete" {
			call("PATCH", "tus/"+name, data[128:], 204, "Upload-Offset", "128", "Content-Type", "application/offset+octet-stream")
		}
	}
	call("POST", "share/complete", []byte("{}"), 200, "Content-Type", "application/json")
	conn, err := net.Dial("tcp", address)
	check(err)
	defer conn.Close()
	_, err = fmt.Fprintf(conn, "PATCH /api/tus/incomplete HTTP/1.1\r\nHost: %s\r\nX-Auth: %s\r\nContent-Type: application/offset+octet-stream\r\nUpload-Offset: 128\r\nContent-Length: 1048576\r\nExpect: 100-continue\r\n\r\n", address, token)
	check(err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	check(err)
	if resp.StatusCode != 100 {
		panic(resp.Status)
	}
	_, err = conn.Write(data[:65536])
	check(err)
	fmt.Println("HY_CUT_NOW")
	time.Sleep(time.Minute)
}
