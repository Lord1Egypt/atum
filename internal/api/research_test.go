package api

import (
	"net/http"
	"testing"
)

func TestEvaluateEndpointValidation(t *testing.T) {
	srv := inputServer(t)
	for body, want := range map[string]int{
		`{"symbol":"X","exchange":"nope","days":30}`:                            http.StatusBadRequest,
		`{"symbol":"X","exchange":"paper","days":30,"strategies":["momentun"]}`: http.StatusBadRequest,
		`{"symbol":"X","exchange":"paper","days":999999}`:                       http.StatusBadRequest,
		`{"symbol":"X","exchange":"paper","days":30,"capital":-1}`:              http.StatusBadRequest,
		`{"symbol":"X","exchange":"paper","days":30,"extra":true}`:              http.StatusBadRequest,
		`{"exchange":"paper","days":30}`:                                        http.StatusBadRequest,
	} {
		if w := send(srv, "POST", "/api/v1/research/evaluate", body); w.Code != want {
			t.Errorf("%s: got %d %s", body, w.Code, w.Body.String())
		}
	}
	// The simulator has no candles: an explicit upstream error, not fake data.
	if w := send(srv, "POST", "/api/v1/research/evaluate", `{"symbol":"BTC/USDT","exchange":"paper","days":30}`); w.Code != http.StatusBadGateway {
		t.Errorf("no candle source: got %d %s", w.Code, w.Body.String())
	}
}
