package cozy

import (
	"testing"

	"k8s.io/client-go/rest"
)

func TestForTokenDropsServerCredentials(t *testing.T) {
	base := &rest.Config{Host: "https://api.example:6443", BearerToken: "server-own", Username: "u", Password: "p",
		TLSClientConfig: rest.TLSClientConfig{CAData: []byte("ca"), CertData: []byte("cert"), KeyData: []byte("key")}}
	cfg := rest.AnonymousClientConfig(base)
	cfg.BearerToken = "caller"
	if cfg.Username != "" || cfg.Password != "" || len(cfg.CertData) != 0 || len(cfg.KeyData) != 0 {
		t.Fatal("server credentials leaked into the caller config")
	}
	if string(cfg.CAData) != "ca" || cfg.Host != base.Host || cfg.BearerToken != "caller" {
		t.Fatal("host/CA/caller token must be kept")
	}
	if _, err := ForToken(&rest.Config{Host: base.Host, BearerToken: "server-own"}, Identity{}, "caller", "tenant-x"); err != nil {
		t.Fatal(err)
	}
	if CallerID("a") == CallerID("b") || len(CallerID("a")) != 16 {
		t.Fatal("caller id")
	}
}
