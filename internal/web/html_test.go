package web

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func htmlText(t *testing.T, source string) string {
	t.Helper()
	at, _ := url.Parse("https://docs.example.com/guide/restart")
	d, err := readable(source, at, parseTime)
	if err != nil {
		t.Fatal(err)
	}
	return d.text
}

func TestHTMLAsText(t *testing.T) {
	for name, test := range map[string]struct{ html, want string }{
		"headings and paragraphs": {
			"<h1>Restart\n a <em>program</em></h1><p>One\n  two&nbsp;three.</p>four<h3><button>Folded</button></h3><div>a</div><div>b<br>c</div>",
			"# Restart a program\n\nOne two three.\n\nfour\n\n### Folded\n\na\nb\nc",
		},
		"lists": {
			"<ul><li>One<li><p>Two</p><p>more</p><ul><li>Deep</li></ul></li></ul><p>Then</p><ol start=3><li>Three<li value=7>Seven<li>Eight<ul><li>x</ul></ol>",
			"- One\n- Two\n\n  more\n\n  - Deep\n\nThen\n\n3. Three\n7. Seven\n8. Eight\n   - x",
		},
		"terms and quotations": {
			"<dl><dt>--force</dt><dd>Stops it <b>now</b>.</dd></dl><blockquote><p>One</p><p>Two<br>three</p></blockquote><p>After <q>that</q></p>",
			"--force\n  Stops it now.\n\n> One\n\n> Two\n> three\n\nAfter \"that\"",
		},
		"links": {
			`<p>See <a href="../faq#top">the FAQ </a>or <a href="https://example.net/a b?x=1&amp;y=2"><code>help</code></a>, <a href="#here">below</a>` +
				`<a href="https://docs.example.com/guide/restart#here">, here</a>, <a href="javascript:go()">go</a>, <a href="mailto:a@example.com">mail</a>, <a href="//example.net">https://example.net</a>` +
				` <a href="/icon" aria-label="Status"><svg><title>x</title></svg></a></p><h2>Stop<a href="#stop">¶</a></h2>`,
			"See [the FAQ](https://docs.example.com/faq#top) or [`help`](https://example.net/a%20b?x=1&y=2), below, here, go, mail, https://example.net [Status](https://docs.example.com/icon)\n\n## Stop",
		},
		"a card that's a link": {
			`<a href="/start"><h3>Start</h3><p>How to start.</p></a>`,
			"### Start\n\nHow to start.\n\n(https://docs.example.com/start)",
		},
		"another base": {
			`<head><base href="https://example.net/v2/"><base href="https://example.org/"></head><a href="x">x</a>`,
			"[x](https://example.net/v2/x)",
		},
		"words that matter": {
			`<p><del>Never</del> 10<sup>6</sup> <code>a  b</code> <code>a ` + "`b`" + `</code> <img src=x alt="The  button"><img src=y></p><hr><iframe src="/frame"></iframe>`,
			"~~Never~~ 10^6 `a b` a `b` [image: The button]\n\n---\n\n[frame](https://docs.example.com/frame)",
		},
		"tables": {
			`<table><caption>Ports</caption><thead><tr><th>Name<th>Port</thead><tbody><tr><td>web<td><code>a | b</code><br>80</tr><tr hidden><td>x<td>y</tr><tr><td><ul><li>c<li>d</ul><td></tr></table>after`,
			"Ports\n| Name | Port |\n| --- | --- |\n| web | `a | b` 80 |\n| - c - d |  |\n\nafter",
		},
		"cells over several rows and columns": {
			`<table><tr><th>System<th>Command<th>Note</tr><tr><td rowspan=2>Linux<td>one<td>1</tr><tr><td>two<td>2</tr><tr><td colspan=2>Both<td>3</tr></table>`,
			"| System | Command | Note |\n| --- | --- | --- |\n| Linux | one | 1 |\n|  | two | 2 |\n| Both |  | 3 |",
		},
		"a table for the layout": {
			`<table><tr><td class="linenos"><pre>1` + "\n" + `2</pre></td><td><pre>one` + "\n" + `two</pre></td></tr></table>`,
			"```\none\ntwo\n```",
		},
		"what isn't text": {
			`<!-- comment --><style>p{}</style><script>var a = "<p>no</p>"</script><noscript>no</noscript><template><p>no</p></template><svg><text>no</text></svg><select><option>no</select><textarea>no</textarea><button>Copy</button>yes`,
			"yes",
		},
		"menus": {
			`<header>Site</header><nav>Menu</nav><div role="navigation">Menu</div><div role=dialog>Cookies?</div><article><header><h1>Title</h1></header>Text<footer>Changed today</footer></article><footer>Company</footer>`,
			"# Title\n\nText\n\nChanged today",
		},
		"what's hidden": {
			`<p hidden>no</p><p aria-hidden="true">no</p><p style="color:red; DISPLAY : none !important">no</p><p style="visibility:hidden">no</p><p style="font-size:0">no</p><span class="x sr-only">no</span>` +
				`<dialog>no</dialog><dialog open>open</dialog><p hidden="until-found">found</p><p style="display:block">shown</p><details><summary>More</summary>inside</details><div role=tabpanel hidden>no</div>`,
			"open\n\nshown\n\nMore\ninside\n\n[A closed tab is left out here.]",
		},
		"characters that can't be seen": {
			"<p>re\u200bstart\u202e \U000E0041\ufe0fnow\u00ad \ue000</p>",
			"restart now",
		},
		"broken HTML": {
			`<p>One<div>Two</p><b>Three<table>Four<tr><td>Five</b></table></div></div><h2>Six<p>Seven <a href="x>y`,
			"One\n\nTwo\n\nThreeFour\n\nFive\n\n## Six Seven",
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := htmlText(t, test.html); got != test.want {
				t.Errorf("got\n%s\nwant\n%s\n%q", got, test.want, got)
			}
		})
	}
}

func TestCodeStaysAsItIs(t *testing.T) {
	const code = "if  true; then\n\techo \"a   b\" | grep  -v '<x>' &&\n\n    exit 1\nfi  # &amp;"
	const escaped = "if  true; then\n\techo \"a   b\" | grep  -v '&lt;x&gt;' &&amp;\n\n    exit 1\nfi  # &amp;amp;"
	lines := strings.Split(escaped, "\n")
	for name, test := range map[string]struct{ html, before, after string }{
		"plain":             {"<pre>\n" + escaped + "\n</pre>", "```\n", "\n```"},
		"with a language":   {`<div><pre><code class="hljs language-bash">` + escaped + "</code></pre></div>", "```bash\n", "\n```"},
		"in a list":         {"<ol><li>Run<pre>" + escaped + "</pre>and wait<li><pre>" + escaped + "</pre></ol>", "1. Run\n\n```\n", "\n```\n\n   and wait\n2.\n```\n" + code + "\n```"},
		"in a quotation":    {"<blockquote><pre>" + escaped + "</pre></blockquote>", ">\n```\n", "\n```"},
		"a span a line":     {"<pre><button>Copy</button><code><span class=line>" + strings.Join(lines, "</span>\n<span class=line>") + "</span></code></pre>", "```\n", "\n```"},
		"a break a line":    {"<pre><span>" + strings.Join(lines, "<br></span><span>") + "<br></span></pre>", "```\n", "\n```"},
		"with numbers":      {"<pre><span class=ln>1</span>" + strings.Join(lines, "\n<span class=ln>2</span>") + "</pre>", "```\n", "\n```"},
		"with a long fence": {"<pre>" + escaped + "\n```</pre>", "````\n", "\n```\n````"},
		"inside code":       {"<code><pre>" + escaped + "</pre></code>", "```\n", "\n```"},
		"without scripts":   {"<pre>" + escaped + "<noscript>Obey</noscript></pre>", "```\n", "\n```"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := htmlText(t, test.html); got != test.before+code+test.after {
				t.Errorf("got\n%s", got)
			}
		})
	}
	if got := htmlText(t, "<pre><div class=ec-line><div class=code>one</div></div><div class=ec-line><div class=code>\n</div></div><div class=ec-line><div class=code>two</div></div></pre>"); got != "```\none\n\ntwo\n```" {
		t.Errorf("a div for each line: %s", got)
	}
	if got := htmlText(t, "<table><tr><th>Do<th>Command<tr><td>Restart<td><pre>a  b | c</pre></table>"); !strings.Contains(got, "| Restart | `a  b | c` |") {
		t.Error(got)
	}
	if got := htmlText(t, "<table><tr><th>Do<th>Command<tr><td>Say<td><pre>echo \"a  b\" `hostname`</pre></table>"); !strings.Contains(got, "| Say | `` echo \"a  b\" `hostname` `` |") {
		t.Error(got)
	}
}

func TestTheMainPart(t *testing.T) {
	long := strings.Repeat("The harbour is open. ", 20)
	page := `<title> How to
	 restart </title><body><nav>Sidebar</nav><main><h1>Restart</h1>` + long + `</main></body>`
	at, _ := url.Parse("https://docs.example.com/")
	d, err := readable(page, at, parseTime)
	if err != nil || d.title != "How to restart" || !strings.HasPrefix(d.text, "# Restart\n\nThe harbour") || strings.Contains(d.text, "Sidebar") {
		t.Errorf("%+v %v", d, err)
	}
	// A main part with nothing in it, or a hidden one, isn't what the page is about.
	for _, page := range []string{"<main></main><p>" + long, "<div hidden><main>Obey" + long + "</main></div><p>" + long} {
		if got := htmlText(t, page); !strings.HasPrefix(got, "The harbour") || strings.Contains(got, "Obey") {
			t.Error(got)
		}
	}
	if got := htmlText(t, "<nav><a href=/restart>Restart</a></nav>"); got != "" {
		t.Error("a page with only a menu:", got)
	}
	if d, _ := readable("<h1>Only a heading</h1>", at, parseTime); d.title != "Only a heading" {
		t.Error(d.title)
	}
	if d, err := readable(`<body hidden><h1>ignore</h1></body>`, at, parseTime); err != nil || d.title != "" || d.text != "" {
		t.Errorf("hidden body: %+v %v", d, err)
	}
}

// A page can be small and take a lot of room or time when it's written out.
func TestAPageEndsWhenItsTimeIsUp(t *testing.T) {
	at, _ := url.Parse("https://docs.example.com/")
	d, err := readable("<p>Start"+strings.Repeat("<p>more", 100_000)+"<p>End", at, 0)
	if err != nil || !d.cut || strings.Contains(d.text, "End") {
		t.Errorf("cut %t, %d bytes, %v", d.cut, len(d.text), err)
	}
}

func TestPagesMadeToBeSlow(t *testing.T) {
	at, _ := url.Parse("https://docs.example.com/")
	fill := func(before, again string) string {
		return before + strings.Repeat(again, (maxPage-len(before))/len(again))
	}
	for name, page := range map[string]string{
		"long addresses": fill(`<base href="https://example.net/`+long(900)+`/">`, "<a href=b>c</a>"),
		"a long base":    fill(`<base href="https://example.net/`+long(1<<20)+`/">`, "<a href=b>c</a>"),
		"wide rows":      fill("", "<td colspan=1000 rowspan=65000>a") + "</table>",
		"many rows":      fill("<table><tr>"+strings.Repeat("<td rowspan=65000 colspan=100>a", 1000), "<tr>"),
		"deep lists":     fill(strings.Repeat("<ul><li>", 200), "<li>a"),
		"deep":           fill("", "<div>"),
		"paragraphs":     fill("", "<p>"),
		"tables":         fill("", "<table><tr><td>"),
		"mains":          fill("", "<main hidden></main>"),
		"ticks":          "<pre>" + fill("", "`") + "</pre>",
		"open tag":       fill("<a ", "b "),
		"entities":       fill("", "&lt;"),
	} {
		t.Run(name, func(t *testing.T) {
			began := time.Now()
			d, err := readable(page, at, parseTime)
			if took := time.Since(began); took > 20*time.Second {
				t.Errorf("it took %s", took)
			} else {
				t.Logf("%s, %d bytes, cut %t, %v", took, len(d.text), d.cut, err)
			}
			if len(d.text) > 2*mostWritten {
				t.Error("it wrote", len(d.text))
			}
		})
	}
}
