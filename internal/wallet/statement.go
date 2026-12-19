package wallet

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

// SanitizeCSVCell prefixes a single quote to values starting with spreadsheet formula triggers.
func SanitizeCSVCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	default:
		return s
	}
}

func (h *Handler) streamStatement(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r.PathValue("id"), "id")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	pgStore, ok := h.svc.store.(*PGStore)
	if !ok {
		httpx.Error(w, r, h.logger, apperr.Internal(fmt.Errorf("statement export requires pg store")))
		return
	}

	now := time.Now().UTC()
	fromAt := now.Add(-30 * 24 * time.Hour)
	toAt := now.Add(time.Minute)
	if raw := strings.TrimSpace(r.URL.Query().Get("from")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Error(w, r, h.logger, apperr.Validation("invalid from timestamp", map[string]string{"from": "must be RFC3339"}))
			return
		}
		fromAt = parsed.UTC()
	}
	if raw := strings.TrimSpace(r.URL.Query().Get("to")); raw != "" {
		parsed, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			httpx.Error(w, r, h.logger, apperr.Validation("invalid to timestamp", map[string]string{"to": "must be RFC3339"}))
			return
		}
		toAt = parsed.UTC()
	}

	cursorID := int64(0)
	if rawCursor := strings.TrimSpace(r.URL.Query().Get("cursor")); rawCursor != "" {
		parsed, err := DecodeCursor(rawCursor)
		if err != nil {
			httpx.Error(w, r, h.logger, apperr.Validation("invalid cursor", map[string]string{"cursor": err.Error()}))
			return
		}
		cursorID = parsed
	}

	wal, err := pgStore.GetWallet(r.Context(), id)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}

	// Stream rows via pgx cursor on the dedicated reports bulkhead pool without buffering whole file in RAM.
	tx, err := pgStore.reportsDB().BeginTx(r.Context(), pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		httpx.Error(w, r, h.logger, apperr.Internal(err))
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	rows, err := tx.Query(r.Context(), `
		SELECT e.id, e.transaction_id, t.description, e.direction::text, e.amount, e.currency, e.created_at
		FROM entries e
		JOIN transactions t ON t.id = e.transaction_id
		WHERE e.account_id = $1
		  AND e.created_at >= $2
		  AND e.created_at <= $3
		  AND ($4::bigint = 0 OR e.id < $4::bigint)
		ORDER BY e.created_at DESC, e.id DESC`,
		id, fromAt, toAt, cursorID,
	)
	if err != nil {
		httpx.Error(w, r, h.logger, apperr.Internal(err))
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="statement-%s.csv"`, wal.ID.String()))
	w.WriteHeader(http.StatusOK)

	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"entry_id", "transaction_id", "wallet_name", "description", "direction", "amount", "currency", "created_at"})
	for rows.Next() {
		var entryID int64
		var txID uuid.UUID
		var desc, dir, cur string
		var amt int64
		var created time.Time
		if err := rows.Scan(&entryID, &txID, &desc, &dir, &amt, &cur, &created); err != nil {
			break
		}
		_ = cw.Write([]string{
			strconv.FormatInt(entryID, 10),
			txID.String(),
			SanitizeCSVCell(wal.Name),
			SanitizeCSVCell(desc),
			dir,
			strconv.FormatInt(amt, 10),
			cur,
			created.UTC().Format(time.RFC3339),
		})
	}
	cw.Flush()
}
