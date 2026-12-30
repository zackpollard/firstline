package integration

// Provider is what the console knows about a provider. Those that are built in are in its own files,
// and it asks for those of plugins.
type Provider struct {
	Kind         string          `json:"kind"`
	Name         string          `json:"name"`
	Description  string          `json:"description"`
	Capabilities []string        `json:"capabilities"`
	Fields       []ProviderField `json:"fields"`
	Display      any             `json:"display" doc:"What the console shows besides, such as an icon and the steps to set it up. Later versions can have more in it"`
	Plugin       *PluginRef      `json:"plugin,omitempty" doc:"Left out for one that's built in"`
}

type ProviderField struct {
	Field
	Width string `json:"width,omitempty" doc:"short or medium for a value that needs little room"`
}

// Public is the part of it that everybody who signs in may see. It holds no settings.
func (i Info) Public() Provider {
	p := Provider{Kind: i.Kind, Name: i.Name, Description: i.Description, Capabilities: []string{}, Fields: []ProviderField{}, Display: i.Display, Plugin: i.Plugin}
	for _, c := range i.Capabilities {
		p.Capabilities = append(p.Capabilities, c.Name)
	}
	for _, f := range i.Fields {
		p.Fields = append(p.Fields, ProviderField{f, f.Width})
	}
	return p
}
