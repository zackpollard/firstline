**There's a security hole in {{.Names}}. {{if .Guess}}This updates it to the newest commit, and the advisory doesn't say whether that has the fix.{{else}}This updates it to a version with the fix.{{end}} {{if eq .Tests "passed"}}All tests passed.** Nobody gets it until you merge this and release it.{{else if eq .Tests "failed"}}Some tests failed, so don't merge it as it is.**{{else}}The tests didn't finish, so nobody knows whether it works.** They run again tomorrow.{{end}}

{{template "table.md" .}}
{{template "meaning.md" .}}
### What changes

{{range .Changes}}- `{{.Module}}`: {{if not .From}}new, `{{.To}}`{{else if not .To}}not needed any more{{else}}`{{.From}}` to `{{.To}}`{{end}}
{{end}}{{if ne .Now .Version}}- Firstline: `{{.Now}}` to `{{.Version}}`, in every file that names it
{{end}}
{{range .Engines}}{{if .URL}}[What's new in {{.Name}}]({{.URL}}). {{end}}{{end}}{{if .Theirs}}

Somebody had worked on this branch before, for a pull request that's closed. That's on [`{{.Kept}}`]({{.Repo}}/tree/{{.Kept}}) now.{{end}}

### The tests

[This run]({{.RunURL}}) of {{.Commit}} has everything: the Go tests, the attacks on a plugin's process on both processors, the kits, the console and the image. If GitHub shows **Approve workflows to run** below, that would be the same tests again, and you don't need it. It's only about that commit: if this branch has a newer one, look at what GitHub shows for that.

### What to do

{{if ne .Tests "passed" -}}
{{template "off.md" .}}
Then look at the run. If the failure looks like chance, run [Advisories]({{.Repo}}/actions/workflows/advisories.yml) by hand, which tests again and says here how it went. If it needs a change, commit it to this branch. From your first commit on, the check leaves the branch alone. Once everything passes:

{{end -}}
{{if .Guess -}}
0. Read the advisory and what's new. If the fix isn't in there, don't merge this, and leave it open. Once the project has fixed it, run [Advisories]({{.Repo}}/actions/workflows/advisories.yml) by hand. That takes the newest commit there is then.
{{end -}}
1. Merge this.
2. Wait until [the runs on `{{.Base}}`]({{.Repo}}/actions?query=branch%3A{{.Base}}) are green.
3. [Publish {{.Version}}]({{.Publish}}). The form is filled in. Read the notes and press **Publish release**. That makes the tag `v{{.Version}}`, and the workflow [Image]({{.Repo}}/actions/workflows/image.yml) builds the image from it.
4. When Image is green, update your own Firstline.

Everything else on `{{.Base}}` goes out with it{{if .Release}}: [what's new since {{.Release}}]({{.Repo}}/compare/v{{.Release}}...{{.Base}}){{end}}. If that needs words in the notes, add them. From step 1 to step 3 the files on `{{.Base}}` name an image that isn't there yet, so don't leave long between them.

If you don't want this, close it. Then nobody asks again about these advisories.
