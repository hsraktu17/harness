package review

import "testing"

// FuzzParseTestJSON: test output from any repo must never crash the review.
func FuzzParseTestJSON(f *testing.F) {
	f.Add(sampleTestJSON)
	f.Add(`{"Action":"fail"}`)
	f.Add("FINDING {\"id\":\"x\"}\n{")
	f.Fuzz(func(t *testing.T, s string) {
		tr := parseTestJSON(s)
		for _, fd := range tr.Findings {
			if fd.ID == "" || fd.Severity < Info || fd.Severity > Critical {
				t.Fatalf("bad finding %+v", fd)
			}
		}
		_ = testFailureFindings(tr, High, "x")
	})
}

// FuzzParseLLMFindings: a model's answer is untrusted text.
func FuzzParseLLMFindings(f *testing.F) {
	f.Add(`<findings>[{"id":"a","severity":"high","title":"t"}]</findings>`)
	f.Add(`<findings></findings>`)
	f.Add(`<findings>[{"title":"x","line":-1}]`)
	f.Fuzz(func(t *testing.T, s string) {
		fs, ok := ParseLLMFindings(s)
		if !ok && fs != nil {
			t.Fatal("findings returned with ok=false")
		}
		for _, fd := range fs {
			if fd.Title == "" || fd.Severity < Info || fd.Severity > Critical {
				t.Fatalf("bad finding %+v", fd)
			}
		}
	})
}

// FuzzScanSecrets: any file content must scan without panicking.
func FuzzScanSecrets(f *testing.F) {
	f.Add([]byte("token=" + fakeToken("AK", "IA", "ABCDEFGHIJKLMNOP")))
	f.Add([]byte{0xff, 0xfe, '\n'})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, fd := range scanSecrets("f", b) {
			if fd.Line < 1 {
				t.Fatalf("bad line %d", fd.Line)
			}
		}
	})
}
