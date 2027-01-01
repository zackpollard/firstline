What this is about has changed. This branch has commits of somebody else, so it stayed as it is. These are the advisories now:

{{template "table.md" .}}
Those commands make the same update as this check would:

```
{{range .Engines}}{{if .URL}}go get {{.Module}}@{{.To}}
{{end}}{{end}}go mod tidy
```

To release it after merging, use [this form]({{.Publish}}) and not the one above.
