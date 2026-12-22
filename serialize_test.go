package eta

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

// The official SDK sample (files/one-doc.json) and its published canonical
// form (files/one-doc-serialized.json.txt) are the golden pair.
func TestSerializeMatchesSDKSample(t *testing.T) {
	doc, err := os.ReadFile("testdata/one-doc.json")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := os.ReadFile("testdata/one-doc-serialized.txt")
	got, err := Serialize(doc)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		for i := 0; i < len(got) && i < len(want); i++ {
			if got[i] != want[i] {
				lo := max(0, i-60)
				t.Fatalf("differs at %d:\n got  …%s\n want …%s", i, got[lo:min(len(got), i+60)], want[lo:min(len(want), i+60)])
			}
		}
		t.Fatalf("length differs: got %d want %d", len(got), len(want))
	}
	sum := sha256.Sum256([]byte(got))
	if hex.EncodeToString(sum[:]) != "d43fae25b02b7e466fa5aa39e5fa45c7d92661e5b0a0e7964e04783bff3c2651" {
		t.Errorf("hash %x", sum)
	}
}

func TestSerializeRules(t *testing.T) {
	in := `{"a":{"bC":"x\"y","n":0.0},"list":[{"v":1},{"v":"عربي"}],"empty":[],"signatures":[{"signatureType":"I","value":"zz"}]}`
	got, err := Serialize([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := `"A""BC""x\"y""N""0.0""LIST""LIST""V""1""LIST""V""عربي""EMPTY"`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
