This release has a newer version of {{.Names}}, because of a security hole:

{{range .Rows}}- [{{.ID}}]({{.URL}}), {{if eq .Severity "not said"}}which doesn't say how bad it is{{else}}{{.Severity}}{{end}}
{{end}}
If you have a plugin that brings code in {{.Languages}}, update soon. Until then switch it off under **Settings > Plugins**.

## Upgrading

Change the image to `{{.Version}}`.
