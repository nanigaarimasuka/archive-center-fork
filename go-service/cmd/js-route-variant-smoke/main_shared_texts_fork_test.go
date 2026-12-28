package main

import (
	"os/exec"
	"testing"
)

func TestPluginPutsSharedTextsBack(t *testing.T) {
	script := extractArchiveCenterJSFunction(t, readArchiveCenterJS(t), "forkJoinSharedTexts") + `
const answer = {
  shared_texts: ["가", "나", ["[", 0, "|", 1, "]"]],
  plan: { final: { shared_text: 2 }, classes: [{ text: { shared_text: 0 } }, { text: { shared_text: 1 } }], none: null, short: "짧음" },
};
forkJoinSharedTexts(answer);
process.stdout.write(JSON.stringify(answer));`
	out, err := exec.Command("node", "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	want := `{"plan":{"final":"[가|나]","classes":[{"text":"가"},{"text":"나"}],"none":null,"short":"짧음"}}`
	if string(out) != want {
		t.Fatalf("got %s\nwant %s", out, want)
	}
}
