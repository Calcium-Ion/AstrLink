package acprelay

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/astrlink/core/contract"
)

// Drive the installed modules through the client APIs, with one Node process
// for both identical prompts. Exercise actual HTTP dispatch, including a
// second origin on loopback which must not receive either credential.
const testHeaderPlugin = `
import {createInterface} from "node:readline"
import {pathToFileURL} from "node:url"
import {join} from "node:path"
const extension = name => import(pathToFileURL(join(process.env.ASTRLINK_ACP_DIR,name)))
const hooks = {}
const sessionID = "same/session"
async function post(base, headers) {
 const response = await fetch(base+"/models/x:streamGenerateContent?alt=sse",{method:"POST",body:"same prompt",headers:{"X-Existing":"keep",...headers}})
 if(!response.ok)throw Error("dispatch failed")
 return response.json()
}
let send
switch (process.env.CLIENT) {
 case "gemini": {
  const {GeminiAgent}=await import("./gemini-TEST.js")
  const agent=new GeminiAgent()
  send=base=>agent.prompt({sessionId:sessionID,call:()=>post(base)})
  break
 }
 case "deepseek_harness": {
  const {apply}=await extension("dsh_headers.mjs")
  apply({on:(name,hook)=>hooks[name]=hook})
  send=async base=>{
   async function* model(){await Promise.resolve();yield await post(base)}
   for await(const result of hooks["llm/stream"]({sessionId:sessionID},model))return result
  }
  break
 }
 default: {
  const {default:plugin}=await extension("index.js")
  if (process.env.CLIENT==="v1"){
   const instance=await plugin.server()
   send=async base=>{
    const output={headers:{}}
    await instance["chat.headers"]({sessionID,model:{api:{url:base}},provider:{options:{}}},output)
    return post(base,output.headers)
   }
  }else{
   await plugin.setup({session:{hook:(name,hook)=>hooks[name]=hook}})
   send=async base=>{
    const request=new Request(base)
    await hooks["http.request"]({sessionID,kind:"primary",request})
    return post(base,Object.fromEntries(request.headers))
   }
  }
 }
}
for await(const line of createInterface({input:process.stdin})){
 const result=await Promise.all([send(process.env.ASTRLINK_ACP_GATEWAY),send(process.env.OTHER)])
 console.log(JSON.stringify(result))
}
hooks.dispose?.()
`

func TestACPClientPluginTurns(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node is required to execute client hooks")
	}
	echo := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("X-Existing") != "keep" {
			t.Error("lost original header")
		}
		_ = json.NewEncoder(w).Encode(callTag{ID: req.Header.Get(contract.ACPCallIDHeader), Proof: req.Header.Get(contract.ACPCallProofHeader)})
	})
	srv := httptest.NewServer(echo)
	defer srv.Close()
	other := httptest.NewServer(echo)
	defer other.Close()
	for _, kind := range []string{"v1", "v2", "deepseek_harness", "gemini"} {
		t.Run(kind, func(t *testing.T) {
			if kind == "gemini" {
				if err := exec.CommandContext(t.Context(), node, "-e", `if(!require('node:module').registerHooks)process.exit(1)`).Run(); err != nil {
					t.Skip("Node lacks module.registerHooks")
				}
			}
			files := map[string]string{
				"package.json":          `{"name":"@google/gemini-cli","type":"module"}`,
				"bundle/gemini.js":      testHeaderPlugin,
				"bundle/gemini-TEST.js": `export class GeminiAgent { async prompt(p){await Promise.resolve();return p.call()} }`,
			}
			args := []string{"acp"}
			client := kind
			var extra string
			switch kind {
			case "v1":
				client = "opencode"
				files[".config/opencode/opencode.json"] = `{"provider":{"local":{"options":{"baseURL":"` + srv.URL + `/v1"}}}}`
				extra = `OPENCODE_CONFIG_CONTENT={"plugin":["existing"]}`
			case "v2":
				client = "opencode"
				files[".config/opencode/opencode.json"] = `{"providers":{"local":{"settings":{"baseURL":"` + srv.URL + `/v1"}}}}`
				extra = `OPENCODE_CONFIG_CONTENT={"plugins":["existing"]}`
			case "deepseek_harness":
				args = []string{"--profile", "acp"}
			case "gemini":
				args = []string{"--acp"}
			}
			fixture := fixtureCmd(t, files, "CLIENT="+kind, "OTHER="+other.URL)
			if extra != "" {
				fixture.Env = append(fixture.Env, extra)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			script := filepath.Join(fixture.Dir, "bundle", "gemini.js")
			cmd := exec.CommandContext(ctx, node, append([]string{script}, args...)...)
			cmd.Dir, cmd.Env, cmd.Stderr = fixture.Dir, fixture.Env, os.Stderr
			tag, hook := configureClient(cmd, client, srv.URL, nil)
			if tag != nil || hook == nil || hook.single {
				t.Fatal("no turn hook")
			}
			defer hook.close()
			switch client {
			case "opencode":
				config, ok := clientObject(launchEnv(cmd)["OPENCODE_CONFIG_CONTENT"])
				field := "plugin"
				if kind == "v2" {
					field = "plugins"
				}
				list, _ := config[field].([]any)
				if !ok || len(list) != 2 || list[0] != "existing" || !strings.Contains(fmt.Sprint(list[1]), filepath.Base(hook.dir)) {
					t.Fatal("plugin list lost")
				}
			case "deepseek_harness":
				if !slices.Contains(cmd.Args, "--patch") || !strings.HasPrefix(cmd.Args[len(cmd.Args)-1], hook.dir) {
					t.Fatal("missing private DSH patch")
				}
			case "gemini":
				if !strings.HasPrefix(cmd.Args[1], "--import=file:") || launchEnv(cmd)["NODE_OPTIONS"] != "" {
					t.Fatal("preload escaped the Gemini invocation")
				}
			}
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = in.Close()
				if err := cmd.Wait(); err != nil {
					t.Error(err)
				}
			}()
			reader := bufio.NewReader(out)
			check := func(want callTag) {
				t.Helper()
				if _, err := fmt.Fprintln(in, "same prompt"); err != nil {
					t.Fatal(err)
				}
				var got []callTag
				if err := readJSON(reader, &got, frameLimit); err != nil {
					t.Fatal(err)
				}
				if len(got) != 2 || got[0] != want || got[1] != (callTag{}) {
					t.Fatal("wrong turn or destination")
				}
			}
			for range 2 {
				tag := hook.prompt(newID(), "same/session")
				if tag == nil {
					t.Fatal("missing ID")
				}
				check(*tag)
				hook.end("same/session")
				check(callTag{})
			}
			hook.close()
			if _, err := os.Stat(hook.dir); !os.IsNotExist(err) {
				t.Fatal("temporary files retained")
			}
		})
	}
}
