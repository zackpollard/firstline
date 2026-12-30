{{if .Stuck}}**There's a security hole in {{.Names}}, and no update that this check could make.**{{else}}**Firstline {{.Release}} has a security hole in {{.Names}}. `{{.Base}}` has the fix, and nobody else gets it until there's a release.**{{end}}

{{template "table.md" .}}
{{template "meaning.md" .}}
### What to do

{{if .Stuck -}}
{{template "off.md" .}}
This check looks again every day. As soon as there's an update, it opens a pull request.{{if .Hand}} What Go said about this one is in [this run]({{.LookURL}}), under "look".{{end}}

{{end -}}
{{if .Waiting -}}
To release the fix:

{{if ne .Now .Version}}- Run `.github/scripts/version.sh {{.Version}}`, and commit and push what it changes.
{{end}}- Wait until [the runs on `{{.Base}}`]({{.Repo}}/actions?query=branch%3A{{.Base}}) are green.
- [Publish {{.Version}}]({{.Publish}}). The form is filled in. Read the notes and press **Publish release**. That makes the tag `v{{.Version}}`, and the workflow [Image]({{.Repo}}/actions/workflows/image.yml) builds the image from it.

{{end -}}
If Firstline isn't affected, write the advisory and why into `seen` in `internal/advisories/engines.go`.

If you close this, nobody asks again about these advisories until there's an update.
