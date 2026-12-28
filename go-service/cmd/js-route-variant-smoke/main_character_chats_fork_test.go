package main

import (
	"os/exec"
	"strings"
	"testing"
)

// A branched chat needs its parent only; the character's other chats must not
// be read, and a Risu without the summaries keeps the old whole read.
func TestReadCharacterWithChatsReadsOnlyTheNamedChats(t *testing.T) {
	src := readArchiveCenterJS(t)
	script := `
const assert=require('node:assert/strict');
let read=[];
const readHostChatFromIndex=async(c,i)=>{read.push([c,i]);return {id:['a','b','c'][i],message:[]};};
let R={getChatChangesFromIndex(){},getChatSummaries:async()=>[null,{characterId:'stable',chats:[{id:'a'},{id:'b'},{id:'c'}]}]};
` + extractArchiveCenterJSAsyncFunction(t, src, "forkReadCharacterWithChats") + `
(async()=>{
 const character=await forkReadCharacterWithChats(1,['c','a',undefined]);
 assert.equal(character.chaId,'stable');
 assert.deepEqual(character.chats.map(c=>c.id),['a','c']);
 assert.deepEqual(read,[[1,0],[1,2]]);
 assert.equal(await forkReadCharacterWithChats(0,['a']),null);
 R={getChatChangesFromIndex(){}};
 assert.equal(await forkReadCharacterWithChats(1,['a']),null);
})().catch(err=>{console.error(err);process.exit(1)});`
	cmd := exec.Command("node", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
