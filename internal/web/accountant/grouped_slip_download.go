package accountant

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"

	"buh/internal/entrepreneur"
	"buh/internal/web/shared"
)

// GroupedSlipType is the approved grouping selector for an entrepreneur's
// current-year payment slips.
type GroupedSlipType string

const (
	GroupedSlipTypeCurrent GroupedSlipType = "current"
	GroupedSlipTypeAdvance GroupedSlipType = "advance"

	// GroupedSlipCountHeader is present on successful ZIP responses and gives
	// the number of PDFs in the archive.
	GroupedSlipCountHeader = "X-Slip-Count"
)

const (
	groupedSlipResultMissing = "missing"
	groupedSlipResultError   = "error"
)

// POST /a/entrepreneurs/{entrepreneurID}/slips/download?type=current|advance
//
// A successful response is application/zip with GroupedSlipCountHeader. A
// non-success response is application/json containing one stable result code.
func (h *Handler) handleGroupedSlipDownload(w http.ResponseWriter, r *http.Request) {
	// Validate the selector before touching any target data. All invalid or
	// unavailable requests use the same result code so this endpoint cannot be
	// used to probe entrepreneurs or slips.
	slipType := GroupedSlipType(r.URL.Query().Get("type"))
	if slipType != GroupedSlipTypeCurrent && slipType != GroupedSlipTypeAdvance {
		writeGroupedSlipResult(w, http.StatusBadRequest, groupedSlipResultError)
		return
	}
	accountantID, ok := h.accountantFromSession(r)
	if !ok {
		writeGroupedSlipResult(w, http.StatusForbidden, groupedSlipResultError)
		return
	}
	entrepreneurID, err := uuid.Parse(r.PathValue("entrepreneurID"))
	if err != nil || h.entrepreneurs == nil || h.slips == nil {
		writeGroupedSlipResult(w, http.StatusBadRequest, groupedSlipResultError)
		return
	}

	e, err := h.entrepreneurs.FindByID(r.Context(), entrepreneurID)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, entrepreneur.ErrNotFound) {
			status = http.StatusBadRequest
		}
		writeGroupedSlipResult(w, status, groupedSlipResultError)
		return
	}
	if e.AccountantID != accountantID {
		writeGroupedSlipResult(w, http.StatusBadRequest, groupedSlipResultError)
		return
	}
	slips, err := h.slips.ListByManagedEntrepreneur(r.Context(), entrepreneurID)
	if err != nil {
		writeGroupedSlipResult(w, http.StatusInternalServerError, groupedSlipResultError)
		return
	}

	wantAdvance := slipType == GroupedSlipTypeAdvance
	currentYear := time.Now().Year()
	downloads := make([]shared.SlipDownload, 0, len(slips))
	for _, slip := range slips {
		if slip.Year == currentYear && slip.Advance == wantAdvance {
			downloads = append(downloads, shared.SlipDownload{
				Record:           slip,
				EntrepreneurName: e.Name,
			})
		}
	}
	if len(downloads) == 0 {
		writeGroupedSlipResult(w, http.StatusNotFound, groupedSlipResultMissing)
		return
	}

	archive, err := shared.ZipSlipPDFs(downloads)
	if err != nil {
		writeGroupedSlipResult(w, http.StatusInternalServerError, groupedSlipResultError)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, shared.SlipArchiveFilename(e.Name, downloads[0].Record.Payer)))
	w.Header().Set(GroupedSlipCountHeader, fmt.Sprint(len(downloads)))
	_, _ = w.Write(archive)
}

func writeGroupedSlipResult(w http.ResponseWriter, status int, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(struct {
		Code string `json:"code"`
	}{Code: code})
}
