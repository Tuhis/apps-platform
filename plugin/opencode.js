// The opencode side of this plugin. What it registers comes from the files that
// Claude Code reads too, so there is one copy of each. It has no dependencies, and
// so nothing to build. Needs opencode 2.
import { readFile } from "node:fs/promises"
import { fileURLToPath } from "node:url"

const name = "ioio-vibe"
const root = fileURLToPath(new URL(".", import.meta.url)).replace(/[\\/]$/, "")

// Tools that let people in, or delete.
const asks = ["share_app", "invite_link", "delete_app"].map((tool) => `${name}_${tool}`)

export default {
  id: name,
  async setup(ctx) {
    const { url, oauth } = JSON.parse(await readFile(`${root}/.mcp.json`, "utf8")).mcpServers[name]
    // The login knows this client with exactly this address. By itself, opencode
    // would use 127.0.0.1, which is refused.
    const redirect_uri = `http://localhost:${oauth.callbackPort}/callback`
    await ctx.mcp.transform((servers) => {
      // Someone's own configuration of the server wins.
      if (!servers.get(name)) servers.set(name, { type: "remote", url, oauth: { client_id: oauth.clientId, redirect_uri } })
    })

    const path = `${root}/skills/publish-app/SKILL.md`
    const [, head, body] = (await readFile(path, "utf8")).match(/^---\r?\n(.*?)\r?\n---\r?\n(.*)$/s)
    const description = head.match(/^description: (.*)$/m)[1].trim()
    const content = body.replaceAll("${CLAUDE_PLUGIN_ROOT}", root)
    await ctx.skill.transform((skills) => skills.add({ id: "publish-app", name: "publish-app", description, path, content }))

    // opencode runs every tool without asking, and ignores the server's hints about
    // which ones it should ask for. A hook also covers agents that people define.
    await ctx.permission.hook("evaluate", (event) => {
      if (event.effect === "allow" && asks.includes(event.action)) event.effect = "ask"
    })
  },
}
