package main

import (
	"os/exec"
	"strings"
	"testing"
)

// An earlier lorebook goes back to the places in Risu it came from.
func TestLorebookPastRestoresIntoTheHost(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required for the lorebook restore fixture")
	}
	src := readArchiveCenterJS(t)
	script := ""
	for _, name := range []string{"lorebookOriginsOf", "hostLorebookEntry", "planLorebookRestore", "lorebookRestoreOperations", "lorebookPastPath"} {
		script += extractArchiveCenterJSFunction(t, src, name) + "\n"
	}
	for _, name := range []string{"readHostLorebookPlaces", "withLorebookOrigins", "readLorebookPast", "restoreLorebookPast"} {
		script += extractArchiveCenterJSAsyncFunction(t, src, name) + "\n"
	}
	script += `
const assert = require("node:assert");
const clone = (value) => value === undefined ? undefined : JSON.parse(JSON.stringify(value));
const lore = (id, content, more) => ({ id, key: id, secondkey: "", insertorder: 100, comment: id + " name", content, mode: "normal", alwaysActive: false, selective: false, ...more });
const scope = { chat_session_id: "s", character_index: 1, chat_index: 0 };
let db, active, posted, asked, answer, past;
function reset() {
  db = {
    enabledModules: ["m1"],
    modules: [
      { id: "m0", name: "Off", lorebook: [lore("off", "unused")] },
      { id: "m1", name: "On", lorebook: [lore("m", "module", { custom: 7 })] },
      { id: "m2", name: "By setting", lorebook: [lore("x", "extra")] },
    ],
    characters: [{ chaId: "other", globalLore: [], chats: [] },
      { chaId: "c", globalLore: [lore("a", "character"), lore("f", "", { mode: "folder" })], chats: [{ id: "chat", message: [], localLore: [lore("b", "chat")] }] }],
  };
  active = ["m1", "m2"]; posted = []; asked = []; answer = true;
}
const R = {
  async getDatabase(keys, options) {
    const pick = (list, fields, id) => list.map((item) => Object.fromEntries([id, ...fields].filter((key) => key in item).map((key) => [key, clone(item[key])])));
    return { enabledModules: clone(db.enabledModules), characters: pick(db.characters, options.include.characters, "chaId"), modules: pick(db.modules, options.include.modules, "id") };
  },
  async getChatFromIndex(character, chat) { return clone(db.characters[character].chats[chat]); },
  async getCurrentLorebookEntries() {
    return clone([...db.characters[1].globalLore, ...db.characters[1].chats[0].localLore, ...db.modules.filter((m) => active.includes(m.id)).flatMap((m) => m.lorebook)]);
  },
  async patchDatabase(operations) {
    const parent = (path) => path.slice(0, -1).reduce((value, key) => value[key], db);
    for (const op of operations) if (op.op === "test") assert.deepStrictEqual(parent(op.path)[op.path.at(-1)], op.value, "test " + op.path);
    for (const op of operations) if (op.op === "replace") parent(op.path)[op.path.at(-1)] = clone(op.value);
    return true;
  },
};
const t = (key) => key;
const tf = (key, values) => key + JSON.stringify(values);
const confirm = (text) => { asked.push(text); return answer; };
const lorebookPastSessionId = () => "s";
const getCurrentChatSessionIdForView = async () => "s";
const getRequestTimeoutSettingMs = () => 1000;
const bridgeFetch = async () => ({ items: past });
async function syncCurrentLorebookReference() {
  posted.push(await withLorebookOrigins(await R.getCurrentLorebookEntries(), scope));
  return { status: "ok", scope };
}
// What the backend answers for a sent lorebook.
const stored = (entries) => clone(entries).map((e) => ({ host_entry_id: e.id, source_identity: e.origin, key: e.key || "", second_key: e.secondkey || "", comment: e.comment || "",
  content: e.content || "", mode: e.mode || undefined, always_active: e.alwaysActive, selective: e.selective, use_regex: e.useRegex, insert_order: e.insertorder,
  folder: e.folder || undefined, extensions_json: JSON.stringify(e.extentions || {}) }));
(async () => {
  reset();
  const first = await withLorebookOrigins(await R.getCurrentLorebookEntries(), scope);
  assert.deepStrictEqual(first.map((e) => e.origin), ["character", "character", "chat", "module:m1", "module:m2"]);

  // Changed everywhere, then restored.
  past = stored(first);
  const before = clone(db);
  db.characters[1].globalLore = [lore("a", "character edited"), lore("new", "added")];
  db.characters[1].chats[0].localLore = [];
  db.modules[1].lorebook[0].content = "module edited";
  assert.strictEqual(await restoreLorebookPast("p"), true);
  assert.deepStrictEqual(db, before);
  assert.strictEqual(asked.length, 1);
  assert(asked[0].includes("place.character") && asked[0].includes("place.chat") && asked[0].includes("On") && !asked[0].includes("By setting"), asked[0]);
  assert.strictEqual(posted.length, 2, "the replaced and the restored lorebook are both stored");
  assert(posted[0].some((e) => e.content === "character edited"));

  // Nothing to change.
  await assert.rejects(restoreLorebookPast("p"), /past.nothing/);
  assert.strictEqual(asked.length, 1);

  // Declined: nothing is written.
  db.characters[1].globalLore = [];
  answer = false;
  assert.strictEqual(await restoreLorebookPast("p"), false);
  assert.deepStrictEqual(db.characters[1].globalLore, []);

  // Edited while the question was open: Risu refuses all of it.
  answer = true;
  const patch = R.patchDatabase;
  R.patchDatabase = async (operations) => { db.characters[1].globalLore = [lore("late", "late")]; return patch(operations); };
  await assert.rejects(restoreLorebookPast("p"), /restoreFailed/);
  assert.strictEqual(db.characters[1].globalLore[0].id, "late");
  R.patchDatabase = patch;

  // A module that is gone, and one that had no entries then.
  reset();
  past = stored(first).filter((e) => e.source_identity !== "module:m2");
  db.modules.splice(1, 1);
  db.characters[1].chats[0].localLore = [];
  await restoreLorebookPast("p");
  assert(asked[0].includes("place.missing"), asked[0]);
  assert.strictEqual(db.characters[1].chats[0].localLore[0].content, "chat");
  assert.strictEqual(db.modules[1].lorebook.length, 1);

  // Stored without origins: back to where the entries are now, else the character.
  reset();
  past = stored(first).map((e) => ({ ...e, source_identity: undefined }));
  db.characters[1].chats[0].localLore[0].content = "chat edited";
  db.characters[1].globalLore.pop();
  await restoreLorebookPast("p");
  assert.deepStrictEqual(db, before);

  // Entries with missing or broken values become entries without them.
  assert.deepStrictEqual(hostLorebookEntry({}, undefined), {});
  assert.deepStrictEqual(hostLorebookEntry({ key: "k", second_key: "", content: "", always_active: false, insert_order: 0, extensions_json: "{broken" }, undefined),
    { key: "k", secondkey: "", content: "", alwaysActive: false, insertorder: 0 });
  // What only Risu knows stays, its cache does not.
  assert.deepStrictEqual(hostLorebookEntry({ key: "new", second_key: "", extensions_json: "{}" }, { key: "old", secondkey: null, extentions: { a: 1 }, loreCache: {}, custom: 7 }),
    { key: "new", secondkey: null, extentions: {}, custom: 7 });
  const nowhere = { character: { origin: "character", entries: [] }, chat: { origin: "chat", entries: [] }, modules: [] };
  assert.deepStrictEqual(planLorebookRestore([], nowhere), { changes: [], missing: 0 });
  assert.deepStrictEqual(planLorebookRestore([{ source_identity: "module:gone" }, { source_identity: "nonsense" }], nowhere), { changes: [], missing: 2 });
  assert.deepStrictEqual(lorebookOriginsOf([], nowhere), []);
  assert.strictEqual(lorebookPastPath("a/b ?"), "/sessions/a%2Fb%20%3F/lorebook-reference/past");
  assert.strictEqual(lorebookPastPath("s", "x/y"), "/sessions/s/lorebook-reference/past/x%2Fy");

  // Without a chat, a character or the permission the entries go out as they are.
  const entries = [lore("a", "text")];
  const read = R.getDatabase, chat = R.getChatFromIndex;
  assert.deepStrictEqual(await withLorebookOrigins(entries, { character_index: null, chat_index: 0 }), entries);
  assert.deepStrictEqual(await withLorebookOrigins(entries, { character_index: 9, chat_index: 0 }), entries);
  for (const answer of [null, undefined, {}, { characters: null, modules: null, enabledModules: null }, { characters: "x" }]) {
    R.getDatabase = async () => answer;
    R.getChatFromIndex = async () => null;
    assert.deepStrictEqual(await withLorebookOrigins(entries, scope), entries);
    await assert.rejects(restoreLorebookPast("p"), { message: "lorebook.past.otherChat" });
  }
  R.getDatabase = async () => { throw new Error("denied"); };
  assert.deepStrictEqual(await withLorebookOrigins(entries, scope), entries);
  R.getDatabase = read; R.getChatFromIndex = chat;

  // Risu refuses to write, or cannot.
  db.characters[1].globalLore = [];
  const unwritten = clone(db);
  R.patchDatabase = async () => false;
  await assert.rejects(restoreLorebookPast("p"), { message: "lorebook.past.restoreDeclined" });
  R.patchDatabase = undefined;
  await assert.rejects(restoreLorebookPast("p"), { message: "lorebook.past.unsupported" });
  R.patchDatabase = patch;
  for (const broken of [null, undefined, "x", {}]) {
    past = broken;
    await assert.rejects(restoreLorebookPast("p"), { message: "lorebook.past.readFailed" });
  }
  assert.deepStrictEqual(db, unwritten);
  past = stored(first);

  // Archived by Risu.
  db.characters[1].chats[0].message = [{ data: "\uEF01COLDSTORAGE\uEF01x" }];
  await assert.rejects(restoreLorebookPast("p"), /archived/);
})().catch((err) => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(nodePath, "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("lorebook restore fixture failed: %v\n%s", err, out)
	}
}
