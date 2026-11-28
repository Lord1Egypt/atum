package api

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Lord1Egypt/atum/internal/ledger"
)

// SetLedger enables the read-only virtual account endpoints.
func (s *Server) SetLedger(store *ledger.Store) { s.ledger = store }

func (s *Server) routeAccounts(r chi.Router) {
	r.Get("/accounts", s.accountsList)
	r.Get("/accounts/{id}/orders", s.accountOrders)
}

type accountView struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	QuoteAsset string            `json:"quote_asset"`
	FeeRate    string            `json:"fee_rate"`
	CreatedAt  time.Time         `json:"created_at"`
	Archived   bool              `json:"archived"`
	Fictional  bool              `json:"fictional"`
	Balances   []balanceView     `json:"balances"`
	Reconciled bool              `json:"reconciled"`
	Error      string            `json:"reconcile_error,omitempty"`
	Meta       map[string]string `json:"meta,omitempty"`
}

type balanceView struct {
	Asset  string `json:"asset"`
	Amount string `json:"amount"`
	Cost   string `json:"cost_basis,omitempty"`
}

// accountsList returns every fictional account with exact decimal balances
// and a live reconciliation check.
func (s *Server) accountsList(w http.ResponseWriter, r *http.Request) {
	if s.ledger == nil {
		writeError(w, http.StatusServiceUnavailable, "virtual ledger is not enabled")
		return
	}
	accts, err := s.ledger.Accounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]accountView, 0, len(accts))
	for _, a := range accts {
		v := accountView{ID: a.ID, Name: a.Name, QuoteAsset: a.QuoteAsset, FeeRate: a.FeeRate.String(),
			CreatedAt: a.CreatedAt, Archived: a.Archived, Fictional: true, Balances: []balanceView{}}
		bals, err := s.ledger.Balances(r.Context(), a.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for _, b := range bals {
			bv := balanceView{Asset: b.Asset, Amount: b.Amount.String()}
			if b.Asset != a.QuoteAsset {
				bv.Cost = b.Cost.String()
			}
			v.Balances = append(v.Balances, bv)
		}
		if err := s.ledger.Reconcile(r.Context(), a.ID); err != nil {
			v.Error = err.Error()
		} else {
			v.Reconciled = true
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// accountOrders returns an account's fills as JSON, or as CSV with
// ?format=csv for export. Amounts are exact decimal strings.
func (s *Server) accountOrders(w http.ResponseWriter, r *http.Request) {
	if s.ledger == nil {
		writeError(w, http.StatusServiceUnavailable, "virtual ledger is not enabled")
		return
	}
	id := chi.URLParam(r, "id")
	acct, err := s.ledger.Account(r.Context(), id)
	if err != nil {
		status := http.StatusInternalServerError
		if err == ledger.ErrAccountNotFound {
			status = http.StatusNotFound
		}
		writeError(w, status, err.Error())
		return
	}
	orders, err := s.ledger.Orders(r.Context(), acct.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="atum-`+acct.ID+`-orders.csv"`)
		cw := csv.NewWriter(w)
		cw.Write([]string{"order_id", "client_order_id", "account", "symbol", "side", "quantity", "price", "fee", "quote_currency", "quote_time", "created_at", "fictional"})
		for _, o := range orders {
			cw.Write([]string{o.ID, csvSafe(o.ClientOrderID), acct.Name, csvSafe(o.Symbol), string(o.Side), o.Quantity.String(), o.Price.String(),
				o.Fee.String(), acct.QuoteAsset, o.QuoteTime.Format(time.RFC3339Nano), o.CreatedAt.Format(time.RFC3339Nano), strconv.FormatBool(true)})
		}
		cw.Flush()
		return
	}
	type orderView struct {
		ID            string    `json:"id"`
		ClientOrderID string    `json:"client_order_id,omitempty"`
		Symbol        string    `json:"symbol"`
		Side          string    `json:"side"`
		Quantity      string    `json:"quantity"`
		Price         string    `json:"price"`
		Fee           string    `json:"fee"`
		QuoteTime     time.Time `json:"quote_time"`
		CreatedAt     time.Time `json:"created_at"`
	}
	out := make([]orderView, 0, len(orders))
	for _, o := range orders {
		out = append(out, orderView{o.ID, o.ClientOrderID, o.Symbol, string(o.Side), o.Quantity.String(), o.Price.String(),
			o.Fee.String(), o.QuoteTime, o.CreatedAt})
	}
	writeJSON(w, http.StatusOK, out)
}

// csvSafe neutralizes values that spreadsheets would evaluate as formulas.
func csvSafe(v string) string {
	if v != "" && (v[0] == '=' || v[0] == '+' || v[0] == '-' || v[0] == '@' || v[0] == '\t' || v[0] == '\r') {
		return "'" + v
	}
	return v
}
