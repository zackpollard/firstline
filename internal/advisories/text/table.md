| Advisory | How bad | Its title | |
| --- | --- | --- | --- |
{{range .Rows -}}
| [{{.ID}}]({{.URL}}) | {{.Severity}} | {{if .Title}}`{{.Title}}`{{end}} | {{if eq .Kind "named"}}The update has the fix that it names{{else if eq .Kind "newest"}}**It doesn't say which version has the fix**{{else if eq .Kind "out"}}It names a version that isn't out yet{{else if eq .Kind "none"}}It names no version with a fix, and we have the newest one{{else if eq .Kind "hand"}}There's something newer, but the update needs a person{{else}}`{{$.Base}}` has the fix, and Firstline {{$.Release}} doesn't{{end}} |
{{end -}}
