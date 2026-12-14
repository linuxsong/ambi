//go:build unix

package singleinstance

import (
	"encoding/json"
	"net"
	"reflect"
	"testing"
)

func TestUnixForwardPathBytes(t *testing.T) {
	server, client := net.Pipe()
	got := make(chan ForwardPayload, 1)
	go serveConn(server, func(p ForwardPayload) { got <- p })
	want := ForwardPayload{
		Arguments:        []string{"--open", "a\xff\xfe\n", "a��\n", "", "文\x80"},
		WorkingDirectory: "/tmp/\xc0\xaf",
		URL:              "app://open",
		ActivationToken:  "token",
	}
	if err := forwardConn(client, want); err != nil {
		t.Fatal(err)
	}
	if p := <-got; !reflect.DeepEqual(p, want) {
		t.Fatalf("received %#v, want %#v", p, want)
	}
}

func TestUnixForwardLegacyJSON(t *testing.T) {
	const legacy = `{"arguments":["文"],"working_directory":"/tmp"}`
	var p ForwardPayload
	if err := json.Unmarshal([]byte(legacy), &p); err != nil {
		t.Fatal(err)
	}
	if data, err := json.Marshal(p); err != nil || string(data) != legacy {
		t.Fatalf("valid UTF-8 wire format = %s, %v", data, err)
	}
	if json.Unmarshal([]byte(`{"argument_bytes":{"0":"/w=="}}`), &p) == nil {
		t.Fatal("accepted bytes for a missing argument")
	}
}
