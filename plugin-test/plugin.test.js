// Runs plugin/ in a real opencode, with a home directory of its own. The server and
// the model are fakes on loopback, so nothing here signs in or publishes anything.
import assert from "node:assert/strict"
import { execFile } from "node:child_process"
import { cp, mkdir, mkdtemp, readFile, rm, stat, writeFile } from "node:fs/promises"
import http from "node:http"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { describe, test } from "node:test"
import { fileURLToPath } from "node:url"

const repo = fileURLToPath(new URL("..", import.meta.url))
const bin = (name, file) => fileURLToPath(new URL(`node_modules/${name}/${file}`, import.meta.url))
const opencode = process.env.OPENCODE ?? bin("@opencode/cli-linux-x64", "bin/opencode")
const claude = process.env.CLAUDE ?? bin("@anthropic-ai/claude-code-linux-x64", "claude")
const asks = ["share_app", "invite_link", "delete_app"]

function run(file, args, options = {}) {
  return new Promise((resolve) => {
    const child = execFile(file, args, { timeout: 60_000, ...options }, (error, stdout, stderr) =>
      resolve({ ok: !error, text: stdout + stderr }))
    child.stdin.end()
    options.each?.(child)
  })
}

async function home(t) {
  const dir = await mkdtemp(join(tmpdir(), "plugin-test-"))
  const env = { PATH: process.env.PATH, HOME: dir, XDG_CONFIG_HOME: `${dir}/.config`, XDG_DATA_HOME: `${dir}/.local/share`,
    XDG_CACHE_HOME: `${dir}/.cache`, XDG_STATE_HOME: `${dir}/.local/state` }
  await mkdir(`${dir}/.config/opencode`, { recursive: true })
  await mkdir(`${dir}/work`)
  t.after(async () => {
    await run(opencode, ["service", "stop"], { env, cwd: dir, timeout: 10_000 })
    await rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
  })
  return { dir, env, cwd: `${dir}/work` }
}

// The server at /mcp, which wants a login, and at /open, which doesn't, the login's
// metadata, and a model that calls the tools in `calls`, all at once.
async function fake(t, calls = []) {
  const seen = { called: [], results: [], prompts: "" }
  const server = http.createServer(async (request, response) => {
    let body = ""
    for await (const part of request) body += part
    const origin = `http://${request.headers.host}`
    const json = (value, status = 200, headers = {}) =>
      response.writeHead(status, { "content-type": "application/json", ...headers }).end(JSON.stringify(value))

    if (request.url === "/mcp")
      return json({}, 401, { "www-authenticate": `Bearer resource_metadata="${origin}/resource", scope="openid"` })
    if (request.url === "/resource") return json({ resource: `${origin}/mcp`, authorization_servers: [origin] })
    if (request.url.startsWith("/.well-known/"))
      return json({ issuer: origin, authorization_endpoint: `${origin}/auth`, token_endpoint: `${origin}/token`,
        response_types_supported: ["code"], code_challenge_methods_supported: ["S256"],
        // As the real login does. opencode would then use a client of its own.
        client_id_metadata_document_supported: true, token_endpoint_auth_methods_supported: ["none"] })

    if (request.url === "/open" && request.method === "POST") {
      const { id, method, params } = JSON.parse(body)
      if (id === undefined) return response.writeHead(202).end()
      const answers = {
        initialize: () => ({ protocolVersion: "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "fake", version: "1" } }),
        "tools/list": () => ({ tools: [...asks, "get_logs"].map((name) => ({ name, description: name, inputSchema: { type: "object", properties: {} } })) }),
        "tools/call": () => (seen.called.push(params.name), { content: [{ type: "text", text: "ok" }] }),
      }
      return json(answers[method] ? { jsonrpc: "2.0", id, result: answers[method]() } : { jsonrpc: "2.0", id, error: { code: -32601, message: "no" } })
    }

    if (request.url === "/v1/chat/completions") {
      const { messages, tools } = JSON.parse(body)
      const results = messages.filter((m) => m.role === "tool")
      if (tools?.length) {
        seen.prompts += JSON.stringify(messages)
        seen.results = results.map((m) => JSON.stringify(m.content))
      }
      response.writeHead(200, { "content-type": "text/event-stream" })
      const send = (delta, finish_reason = null) =>
        response.write(`data: ${JSON.stringify({ id: "1", object: "chat.completion.chunk", created: 1, model: "m", choices: [{ index: 0, delta, finish_reason }] })}\n\n`)
      if (tools?.length && !results.length) {
        send({ role: "assistant", tool_calls: calls.map(([name, input], index) => ({ index, id: `c${index}`, type: "function", function: { name, arguments: JSON.stringify(input) } })) })
        send({}, "tool_calls")
      } else {
        send({ role: "assistant", content: "done" })
        send({}, "stop")
      }
      return response.end("data: [DONE]\n\n")
    }
    response.writeHead(404).end()
  })
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve))
  t.after(() => (server.closeAllConnections(), server.close()))
  return { seen, url: `http://127.0.0.1:${server.address().port}` }
}

// One conversation in which the model calls `calls`.
async function converse(t, { plugin, calls, codemode, agent }) {
  const { seen, url } = await fake(t, calls)
  const at = await home(t)
  await writeFile(`${at.dir}/.config/opencode/opencode.json`, JSON.stringify({
    model: "fake/m",
    plugins: plugin ? [join(repo, "plugin")] : [],
    mcp: { servers: { "ioio-vibe": { type: "remote", url: `${url}/open`, oauth: false, codemode } } },
    providers: { fake: { name: "fake", package: "@opencode/ai/providers/openai-compatible", settings: { baseURL: `${url}/v1`, apiKey: "x" }, models: { m: { name: "m" } } } },
    ...(agent && { agents: { [agent]: { description: "x", mode: "primary" } } }),
  }))
  const { ok, text } = await run(opencode, ["run", ...(agent ? ["--agent", agent] : []), "go"], at)
  assert.ok(ok, text)
  return { ...seen, text }
}

describe("opencode", { concurrency: 3 }, () => {
  const direct = [...asks, "get_logs"].map((tool) => [`ioio-vibe_${tool}`, {}])
  const code = [["execute", { code: 'return await tools["ioio-vibe"].share_app({})' }]]

  // Without the plugin nothing asks. If that changes, the hook may not be needed.
  test("without the plugin, every tool runs", async (t) => {
    const { called } = await converse(t, { plugin: false, calls: direct, codemode: false })
    assert.deepEqual(called.toSorted(), [...asks, "get_logs"].toSorted())
  })
  for (const agent of [undefined, "mine"])
    test(`with it, those that share or delete ask first (agent: ${agent ?? "the default"})`, async (t) => {
      const { called, text } = await converse(t, { plugin: true, calls: direct, codemode: false, agent })
      assert.deepEqual(called, ["get_logs"])
      for (const tool of asks) assert.ok(text.includes(`permission requested: ioio-vibe_${tool}`), text)
    })
  test("the same when the model calls tools from code", async (t) => {
    const [without, with_] = await Promise.all([false, true].map((plugin) => converse(t, { plugin, calls: code })))
    assert.deepEqual(without.called, ["share_app"])
    assert.deepEqual(with_.called, [])
    assert.ok(with_.text.includes("permission requested: ioio-vibe_share_app"), with_.text)
  })

  test("the skill is offered, and points to the templates", async (t) => {
    const { prompts, results } = await converse(t, { plugin: true, calls: [["skill", { id: "publish-app" }]] })
    assert.ok(prompts.includes("Build a small web app and publish it for friends"), "its description")
    assert.ok(results[0].includes(join(repo, "plugin/templates")), results[0])
    assert.ok(!results[0].includes("CLAUDE_PLUGIN_ROOT"))
  })

  test("it installs from a folder of a Git repo, and signs in as the client that the login knows", async (t) => {
    const { url } = await fake(t)
    const at = await home(t)
    const git = (...args) => run("git", ["-c", "user.name=t", "-c", "user.email=t@example.com", ...args], { ...at, cwd: `${at.dir}/repo` })
    await cp(join(repo, "plugin"), `${at.dir}/repo/plugin`, { recursive: true })
    const settings = JSON.parse(await readFile(join(repo, "plugin/.mcp.json"), "utf8"))
    settings.mcpServers["ioio-vibe"].url = `${url}/mcp`
    await writeFile(`${at.dir}/repo/plugin/.mcp.json`, JSON.stringify(settings))
    await git("init", "-q", "-b", "main")
    await git("add", "-A")
    const commit = await git("commit", "-qm", "x")
    assert.ok(commit.ok, commit.text)

    const added = await run(opencode, ["plugin", "add", `git+file://${at.dir}/repo#main::path:plugin`], at)
    assert.ok(added.ok, added.text)
    const [, installed] = (await run("find", [`${at.dir}/.cache`, "-path", "*/ioio-vibe/opencode.js"], at)).text.match(/^(.*)\/opencode\.js$/m)
    for (const file of ["node/.dockerignore", "node/Dockerfile", "python/.dockerignore", "static/Dockerfile"])
      await stat(`${installed}/templates/${file}`)

    // It waits for a browser, so it is stopped once it has printed the link.
    const { text } = await run(opencode, ["mcp", "auth", "ioio-vibe"], { ...at, each: (child) => {
      let out = ""
      child.stdout.on("data", (part) => /\/auth\?\S+\s/.test((out += part)) && child.kill())
    } })
    const link = text.match(/http:\/\/127\.0\.0\.1:\d+\/auth\?\S+/)
    assert.ok(link, text)
    const query = new URL(link[0]).searchParams
    assert.equal(query.get("client_id"), "ioio-vibe")
    assert.equal(query.get("redirect_uri"), "http://localhost:47823/callback")
  })
})

test("the tools that ask are tools of the server", async () => {
  const source = await readFile(join(repo, "publisher/internal/publisher/mcp.go"), "utf8")
  for (const tool of asks) assert.ok(source.includes(`Name: "${tool}"`), tool)
})

test("it is still a plugin and a marketplace for Claude Code", async (t) => {
  const at = await home(t)
  for (const path of ["plugin", "."]) {
    const { ok, text } = await run(claude, ["plugin", "validate", join(repo, path)], at)
    assert.ok(ok, text)
  }
})
