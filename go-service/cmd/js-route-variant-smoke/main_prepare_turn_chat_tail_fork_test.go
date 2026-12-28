package main

import (
	"os/exec"
	"strings"
	"testing"
)

// A long chat's older messages go to /prepare-turn without their text; the
// texts the backend reads must all be there.
func TestPrepareTurnSendsOnlyTheTextsTheBackendReads(t *testing.T) {
	src := readArchiveCenterJS(t)
	script := `
const assert=require('node:assert/strict');
`
	for _, name := range []string{
		"computeOrchestrationDirtyHashOr1c", "auxiliaryMessageContentText", "getPayloadMessageRoleAndText",
		"buildPrepareMessageObservation", "buildPrepareTurnHostObservations",
		"forkActiveChatTextStart", "forkActiveChatRoleObservation", "forkRecentConversationTail",
	} {
		script += extractArchiveCenterJSFunction(t, src, name) + "\n"
	}
	script += `
const message=(role,content,i)=>({role,content,risuMessageIndex:i+3});
const chat=roles=>roles.map((role,i)=>message(role==='u'?'user':'assistant',role+' '+i,i));
const turns=n=>Array.from({length:2*n},(_,i)=>i%2?'a':'u');
const observed=messages=>buildPrepareTurnHostObservations('s','r','model',null,messages,[],null,true,'c').active_chat;

let long=observed(chat([...turns(100),'u']));
assert.equal(long.length,201);
assert.equal(long[0].raw_content,undefined);
assert.deepEqual([long[0].role,long[0].message_index,long[0].observation_ref],['user',3,'active_chat:3']);
assert.equal(long.filter(o=>o.raw_content!==undefined).length,20);
assert.equal(long.at(-1).raw_content,'u 200');
assert.ok(long.at(-1).content_hash);

// a completed turn far back, behind many inputs without a reply
long=observed(chat([...turns(30),...Array(40).fill('u')]));
const first=long.findIndex(o=>o.raw_content!==undefined);
assert.ok(first<=58,'the completed turn before the input keeps its text');
assert.ok(observed(chat(turns(5))).every(o=>o.raw_content!==undefined));

// messages that are only images or blank do not count as a turn
const blank=chat([...turns(30),'u']);
blank[59].content='  ';
assert.equal(forkActiveChatTextStart(blank)<=56,true);

const recent=(roles,n)=>forkRecentConversationTail(chat(roles),n).map(m=>m.content);
assert.deepEqual(recent([...turns(10),'u'],2),['u 16','a 17','u 18','a 19','u 20']);
assert.deepEqual(recent(['a','u','u','a','u','a'],2),['u 1','u 2','a 3','u 4','a 5']);
assert.equal(recent(turns(3),9).length,6);
// the newest input stays, however many replies follow it
assert.deepEqual(recent(['u','a','a','a'],1),['u 0','a 1','a 2','a 3']);
`
	cmd := exec.Command("node", "-")
	cmd.Stdin = strings.NewReader(script)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}
