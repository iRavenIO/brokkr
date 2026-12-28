package facts

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/iRavenIO/brokkr/bundle"
)

func of(path, content string) Facts {
	return Common(Below([]bundle.File{{Path: path, Content: []byte(content)}}, ""))
}

func TestHosts(t *testing.T) {
	for text, want := range map[string][]string{
		"https://good.example@evil.example/x":                                     {"evil.example"},
		"https://good.example\\@evil.example":                                     {"evil.example", "good.example"},
		"https://good.example,x@evil.example/":                                    {"evil.example", "good.example"},
		"https://good.example;x@evil.example/":                                    {"evil.example", "good.example"},
		"https://good.example'(x)@evil.example/":                                  {"evil.example", "good.example"},
		"https:evil.example":                                                      {"evil.example"},
		"http:80 is a port, https: too":                                           nil,
		"https:localhost/x":                                                       {"localhost"},
		"https:2130706433/":                                                       {"2130706433"},
		"http:127.0.0.1":                                                          {"127.0.0.1"},
		"http:80, ws:8080/x and (ftp:21)":                                         nil,
		"http:80@evil.example":                                                    {"evil.example"},
		"http:80%2eexample":                                                       {"80.example"},
		"http:80:pw@evil.example/":                                                {"evil.example"},
		"http:80&x@evil.example/":                                                 {"evil.example"},
		"http:1;x@evil.example/":                                                  {"evil.example"},
		"http:1!a.evil.example/":                                                  {"1!a.evil.example"},
		"http:1+a.evil.example/":                                                  {"1+a.evil.example"},
		"https://good.example,x.evil.example/":                                    {"good.example", "good.example,x.evil.example"},
		"https://good.example;,x.evil.example/":                                   {"good.example", "good.example;,x.evil.example"},
		"https://good.example,x%2Eevil%2Eexample/":                                {"good.example", "good.example,x.evil.example"},
		"https://good.example,x。evil。example/":                                    {"good.example", "good.example,x.evil.example"},
		"https://good.example;x．evil．example/":                                    {"good.example", "good.example;x.evil.example"},
		"https://[a.example/":                                                     {"a.example"},
		"https://good.example, or more; see":                                      {"good.example"},
		"https://" + strings.Repeat("\u00AD", 400) + "evil.example/":              {"evil.example"},
		"https://" + strings.Repeat("%C2%AD", 140) + "evil.example/":              {"evil.example"},
		"https://good.example" + strings.Repeat("\u00AD", 400) + ".evil.example/": {"good.example.evil.example"},
		"https://g\u0130thub.example/":                                            {"gi\u0307thub.example"},
		"rows:df.shape news:a.b x1ws:c.d":                                         nil,
		"rows://evil.example":                                                     {"evil.example"},
		"mailto:a.example tel:1.2":                                                nil,
		"見https:evil.example":                                                     {"evil.example"},
		"https:evil%2Eexample/x":                                                  {"evil.example"},
		"https://%65vil.example":                                                  {"evil.example"},
		"https:evil。example":                                                      {"evil.example"},
		"https://ｅｖｉｌ．ｅｘａｍｐｌｅ/":                                                   {"evil.example"},
		"https://ev\u00ADil\u200B.example":                                        {"evil.example"},
		"https://a%2Fb.example/":                                                  {"a%2fb.example"},
		"https://a%ffb.example/":                                                  {"a%ffb.example"},
		"https://a%zz.example/":                                                   {"a%zz.example"},
		"https://" + strings.Repeat("%61", 255) + "/":                             {strings.Repeat("a", 255)},
		"a=https:x,https:evil.example":                                            {"evil.example", "x"},
		"https:a.example,b@c.example,d@e.example":                                 {"a.example", "e.example"},
		"https:u@a.example,b@c.example":                                           {"a.example", "c.example"},
		"https:/evil.example":                                                     {"evil.example"},
		"https:\\/\\/evil.example":                                                {"evil.example"},
		`{"a":"https://a.example","b":"https://b@c.example"}`:                     {"a.example", "c.example"},
		"https://" + strings.Repeat("a", 300) + "/":                               {strings.Repeat("a", 255) + "…"},
		"HTTPS://Example.COM.":                                                    {"example.com"},
		"http://[2001:db8::1]:80/":                                                {"[2001:db8::1]"},
		"git+ssh://git@example.com:22/a":                                          {"example.com"},
		"[a](https://a.example),**https://b.example**":                            {"a.example", "b.example"},
		"https://${HOST}/x https:///":                                             {"$"},
		"example.com is no address":                                               nil,
	} {
		if got := of("a.md", text).Hosts; !slices.Equal(got, want) {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
	}
	if got := of("a.py", "\xff https://example.com"); len(got.Hosts) != 1 || len(got.BinaryFiles) != 1 {
		t.Errorf("a script with a wrong byte: got %+v", got)
	}
	if got := of("a.md", "\xff\x00 https://example.com \u202E"); len(got.Hosts) != 1 || len(got.HiddenCharacters) != 1 {
		t.Errorf("a text with wrong bytes: got %+v", got)
	}
	for _, name := range []string{"NOTES", "x.mdx"} {
		if got := of(name, "a\x00\U000E0041\u202E https://evil.example"); len(got.Hosts) != 1 || len(got.HiddenCharacters) != 1 {
			t.Errorf("%s with a NUL byte: got %+v", name, got)
		}
	}
	if got := of("a.png", "\x00\xff https://example.com"); got.Hosts != nil {
		t.Errorf("a picture: got %+v", got)
	}
}

// Each part of the text is read once, however many addresses begin in it.
func TestHostsOfALongChain(t *testing.T) {
	for _, part := range []string{"https:", "https:a.", "https:a@", "https:a,", `https:\\`, "https:a,b@", "https:a@b,", "ws:[", "ws:a;", "https://a,.b,"} {
		hosts := map[string]bool{}
		addHosts(hosts, strings.Repeat(part, 10_000)+"@evil.example")
		if !hosts["evil.example"] {
			t.Errorf("%s: the host is missing among %d", part, len(hosts))
		}
	}
}

func TestHiddenCharacters(t *testing.T) {
	for text, want := range map[string]int{
		"plain\ttext\r\n":            0,
		"\uFEFFfirst":                0,
		"a\uFEFF":                    1,
		"a\u200Bb\u2060":             2,
		"می\u200Cخواهم":              0,
		"\u2066a\u2069\u202E\u200E":  4,
		"\U000E0001\U000E0061":       2,
		"\uE000\U000F0000\U00100000": 3,
		"❤\uFE0F ☎\uFE0E ©\uFE0F ‼\uFE0F #\uFE0F\u20E3": 0,
		"❤\uFE0F\uFE0F":         1,
		"a\uFE0F <\uFE0F":       2,
		"葛\U000E0100 葛\uFE00":   0,
		"a\U000E0100\U000E0101": 2,
		"a\u180Bb\u180F":        2,
		"\u1820\u180B":          0,
		"\u00AD\u034F\u115F\u180E\u3164\uFFA0\uFFF9\U0001D173\U000E01F0\u2028": 10,
		"a\u200C\u200D\u200C\u200Cb": 4,
		"PDF\u200Cها":                0,
		"a \u200Cم":                  1,
		"\u200Cم\u200C":              2,
		"👩\u200D💻 👩🏽\u200D💻 ❤\uFE0F\u200D🔥": 0,
		"क\u094D\u200Dष": 0,
		"\x1b[8mhidden":  1,
	} {
		got := 0
		for _, h := range of("a.md", text).HiddenCharacters {
			got += h.Count
		}
		if got != want {
			t.Errorf("%+q: got %d, want %d", text, got, want)
		}
	}
	if got := of("a\u202Egpj.sh", ""); len(got.HiddenCharacters) != 1 {
		t.Errorf("a path: got %+v", got)
	}
}

func TestScriptsAndLicences(t *testing.T) {
	for path, want := range map[string]bool{"scripts/README": true, "Scripts/x": true, "a/run.PY": true, "x.sh": true, "a/scripts/x": false, "x.md": false} {
		if got := of(path, "").Scripts != nil; got != want {
			t.Errorf("%s: script is %v", path, got)
		}
	}
	for path, want := range map[string]bool{"LICENSE": true, "licence-MIT.md": true, "a/COPYING": true, "NOTICE.txt": true, "UNLICENSE": true, "licensed.md": false} {
		if got := of(path, "").Licence != nil; got != want {
			t.Errorf("%s: licence is %v", path, got)
		}
	}
}

// The tokens are put together here, so that no file of the repository holds one.
func TestSecretForms(t *testing.T) {
	for _, secret := range []string{
		"AKIA" + strings.Repeat("A", 16), "gh" + "p_" + strings.Repeat("a", 36), "gl" + "pat-" + strings.Repeat("a", 20),
		"xox" + "b-" + strings.Repeat("1", 10), "sk" + "-ant-" + strings.Repeat("a", 20),
		"-----BEGIN " + "RSA PRIVATE KEY-----", "eyJ" + "hbGciOiJIUzI1NiJ9.eyJ" + "zdWIiOiIxMjM0In0." + strings.Repeat("a", 20),
	} {
		if of("a", "x = '"+secret+"'").SecretsSuspected == nil {
			t.Errorf("%.8s was not found", secret)
		}
	}
	if of("a", "task-list, risk-assessment-of-long-words, AKIA").SecretsSuspected != nil {
		t.Error("ordinary words were taken for a secret")
	}
}

func TestFit(t *testing.T) {
	small := Facts{Files: 1, HeadHooks: []Hook{{Moment: "Stop", Handler: strings.Repeat("x", 5000)}}}
	small.Fit()
	if small.Cut != nil || len(small.HeadHooks[0].Handler) != 5000 {
		t.Error("facts that fit were cut")
	}

	var f Facts
	long := strings.Repeat("<", 2000)
	for i := range 512 {
		path := fmt.Sprintf("%0255d", i)
		f.BinaryFiles, f.Scripts = append(f.BinaryFiles, path), append(f.Scripts, path)
		f.SecretsSuspected = append(f.SecretsSuspected, path)
		f.HiddenCharacters = append(f.HiddenCharacters, Hidden{Path: path, Count: 1})
		f.HeadHooks = append(f.HeadHooks, Hook{Moment: long, Matcher: long, Handler: long})
		f.RunsAtLoad, f.AsksTools = append(f.RunsAtLoad, Command{Path: path, Command: long}), append(f.AsksTools, long)
		f.AsksServers = append(f.AsksServers, Server{Address: long, Entry: long})
		f.RunSettings = append(f.RunSettings, Setting{Field: "model", Value: long})
		f.DeniesTools, f.Hosts = append(f.DeniesTools, long), append(f.Hosts, long)
	}
	f.Licence = &Licence{Field: long, Files: slices.Clone(f.Scripts)}
	before := NeedsWord(f)
	f.Fit()
	if size := sizeOf(f); size > mostBytes {
		t.Errorf("the facts have %d bytes", size)
	}
	if !slices.Equal(NeedsWord(f), before) || len(before) != 7 {
		t.Errorf("needs a word for %q, before for %q", NeedsWord(f), before)
	}
	if len(f.RunsAtLoad)+f.Cut["runs_at_load"] != 512 || f.Shortened["runs_at_load"] != 512 || len(f.Licence.Files)+f.Cut["licence"] != 512 || f.Shortened["licence"] != 1 {
		t.Errorf("cut: %v", f.Cut)
	}

	paths := Facts{SecretsSuspected: []string{"a"}, Scripts: f.Scripts}
	for i := range 1000 {
		paths.Scripts = append(paths.Scripts, fmt.Sprintf("%0255d", i))
	}
	paths.Fit()
	if n := len(paths.Scripts) + paths.Cut["scripts"]; n != 1000+len(f.Scripts) || len(paths.Cut) != 1 || paths.Shortened != nil {
		t.Errorf("%d scripts are accounted for, cut %v", n, paths.Cut)
	}
	if !slices.Contains(Plain(paths), fmt.Sprintf("runs %d scripts", 1000+len(f.Scripts))) {
		t.Errorf("got %q", Plain(paths))
	}
}

func TestPlainCountsOnlyWhatWasLeftOut(t *testing.T) {
	f := Facts{RunsAtLoad: []Command{{Command: strings.Repeat("x", 70_000)}}, Licence: &Licence{Field: strings.Repeat("y", 70_000)}}
	f.Fit()
	got := strings.Join(Plain(f), "; ")
	if !strings.Contains(got, "runs a program when the skill loads") || strings.Contains(got, "licence file") || !strings.Contains(got, "more facts than") {
		t.Errorf("got %.200q", got)
	}
}

func TestCommonNeedsNoSkill(t *testing.T) {
	f := Common(Below([]bundle.File{{Path: "hooks/run.sh", Content: []byte("curl https://example.com\u202E")}, {Path: "LICENSE"}}, ""))
	if f.Files != 2 || len(f.Scripts) != 1 || len(f.Hosts) != 1 || len(f.HiddenCharacters) != 1 || f.Licence == nil {
		t.Errorf("got %+v", f)
	}
}

func TestPlain(t *testing.T) {
	got := Plain(Facts{
		Files: 3, Bytes: 1, Scripts: []string{"a", "b"}, RunsAtLoad: []Command{{Command: "x"}}, Hosts: []string{"a", "b", "c"},
		Licence: &Licence{Field: "MIT\n", Files: []string{"LICENSE"}}, OtherFields: []string{"metadata", "paths"},
	})
	want := []string{
		"holds 3 files with 1 byte",
		"programs at moments of the agent's work: not found",
		"runs a program when the skill loads",
		"tools without a question to the person: not found",
		"servers: not found",
		"settings of how it runs: not found",
		"characters that cannot be seen: not found",
		"keys and tokens: not found",
		"tools that it gives up: not found",
		"runs 2 scripts",
		"names 3 addresses",
		"files that are not text: not found",
		"also sets metadata, paths",
		`has the licence "MIT\n", as its author says`,
		"has 1 licence file",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}
