package provider

import (
	"strings"

	"memo/internal/localonly"
)

// SubscriptionsName is the Name of the custom provider in front of the bundled
// CLIProxyAPI. Its address is this computer, but what it receives goes on to the
// vendor of the account.
const SubscriptionsName = "Subscriptions"

// OnThisComputer reports whether what is sent to cfg stays on this computer: the
// built-in engine, or an Ollama or own server at an address of this computer.
func OnThisComputer(cfg ProviderConfig) bool {
	return staysHere(cfg, cfg.Model)
}

func staysHere(cfg ProviderConfig, model string) bool {
	switch cfg.Type {
	case ProviderLlamaCPP, ProviderOllama, ProviderCustom, ProviderCustomAnthropic:
	default:
		return false
	}
	// Ollama passes the models with this ending on to its own cloud.
	model = strings.ToLower(model)
	if cfg.Name == SubscriptionsName || strings.HasSuffix(model, "-cloud") || strings.HasSuffix(model, ":cloud") {
		return false
	}
	address := cfg.BaseURL
	if address == "" {
		address = DefaultBaseURL(cfg.Type)
	}
	return localonly.IsHere(address)
}

// Allowed returns a *localonly.Error when "Only on this computer" is on and
// asking cfg for model would send something away. It is the one gate for chat
// and image models: NewProvider asks it for a provider made for one call, the
// Router right before each request, since its instances outlive a change of the
// switch.
//
// An empty model is the one in cfg.
func Allowed(cfg ProviderConfig, model string) error {
	if model == "" {
		model = cfg.Model
	}
	if !localonly.On() || staysHere(cfg, model) {
		return nil
	}
	name := cfg.Name
	if name == "" {
		name = string(cfg.Type)
	}
	return &localonly.Error{To: name}
}
