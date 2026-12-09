// Package nokind has a subset and no +state:derived for it to read.
package nokind

// +state:subset=Object.Spec.ProviderID
type inputs struct{ providerID string }
