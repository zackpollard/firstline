{{if .Rows}}There's more now, so this has changed:

{{template "table.md" .}}
{{end}}{{if eq .Tests "passed"}}All tests passed{{else if eq .Tests "failed"}}Some tests failed{{else}}The tests didn't finish{{end}} on {{.Commit}}: [the run]({{.RunURL}}).{{if .Kept}}

Without what's in the list above, all tests passed. That smaller update is on a branch of its own now, `{{.Kept}}`. If you don't want to wait for the rest, [open a pull request with it]({{.Repo}}/compare/{{.Base}}...{{.Kept}}?expand=1), and merge and release that. Then this one goes on with the rest.{{end}}
