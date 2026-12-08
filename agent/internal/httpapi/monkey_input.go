package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zhoujun94511/xtest-nova/agent/internal/exploration"
	"github.com/zhoujun94511/xtest-nova/agent/internal/runner"
)

func (a *API) runMonkeyPicker(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token    string `json:"token"`
		Activity string `json:"activity"`
		Phase    string `json:"phase"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil || req.Activity == "" {
		fail(w, http.StatusBadRequest, errors.New("expected picker activity and session token"))
		return
	}
	owner, ok := a.runner.(interface {
		AuthorizePicker(string) (runner.RunConfig, context.Context, bool)
	})
	if !ok || a.explorer == nil {
		fail(w, http.StatusServiceUnavailable, errors.New("Runner picker service unavailable"))
		return
	}
	a.pickerMu.Lock()
	defer a.pickerMu.Unlock()
	c, session, allowed := owner.AuthorizePicker(req.Token)
	if !allowed || c.PickerFixtureSHA256 == "" {
		fail(w, http.StatusForbidden, errors.New("picker is disabled or Runner session is inactive"))
		return
	}
	if req.Phase != "" && (a.pickerSession != c.RequestID || req.Phase != a.pickerPhase || req.Phase == "dismiss") {
		fail(w, http.StatusConflict, errors.New("picker phase is out of sequence"))
		return
	}
	ctx, cancel := context.WithTimeout(session, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	policy := exploration.Config{Package: c.Package, BlockedRegions: c.BlockedRegions, ControlBlacklist: c.ControlBlacklist, StopOnScreenOff: c.StopOnScreenOff}
	phase, err := a.explorer.RunHostedPicker(ctx, c.Package, req.Activity, c.PickerFixtureSHA256, req.Phase, policy)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	a.pickerSession, a.pickerPhase = c.RequestID, phase
	writeJSON(w, http.StatusOK, map[string]string{"phase": phase})
}

type monkeyControlAuthorizer interface {
	AuthorizeControlToken(string) (runner.State, bool)
}

func (a *API) runMonkeyInputText(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	var request struct {
		Token string `json:"token"`
		Text  string `json:"text"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	if !utf8.ValidString(request.Text) || len(request.Text) > 4096 || strings.ContainsRune(request.Text, '\x00') {
		fail(w, http.StatusBadRequest, errors.New("invalid UTF-8 text"))
		return
	}
	authorizer, ok := a.runner.(monkeyControlAuthorizer)
	if !ok {
		fail(w, http.StatusServiceUnavailable, errors.New("runner control authorization unavailable"))
		return
	}
	a.executionMu.Lock()
	defer a.executionMu.Unlock()
	inputContext, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	state, authorized := authorizer.AuthorizeControlToken(request.Token)
	if !authorized {
		fail(w, http.StatusForbidden, errors.New("invalid or inactive Runner control token"))
		return
	}
	foreground, err := a.device.ForegroundPackage(inputContext)
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	if foreground != state.Package {
		fail(w, http.StatusConflict, errors.New("runner target package is not foreground"))
		return
	}
	if a.scrcpy == nil {
		fail(w, http.StatusServiceUnavailable, errors.New("scrcpy text injection unavailable"))
		return
	}
	if err := a.scrcpy.InjectText(inputContext, request.Text); err != nil {
		fail(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (a *API) runMonkeyGesture(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var request struct {
		Token    string `json:"token"`
		Activity string `json:"activity"`
		Kind     string `json:"kind"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil || request.Activity == "" || (request.Kind != "rotate" && request.Kind != "pinch") {
		fail(w, http.StatusBadRequest, errors.New("expected foreground activity and pinch or rotate gesture"))
		return
	}
	authorizer, ok := a.runner.(monkeyControlAuthorizer)
	if !ok || a.explorer == nil {
		fail(w, http.StatusServiceUnavailable, errors.New("Runner gesture service unavailable"))
		return
	}
	a.executionMu.Lock()
	defer a.executionMu.Unlock()
	state, authorized := authorizer.AuthorizeControlToken(request.Token)
	if !authorized || !state.AdvancedGesturesAllowed {
		fail(w, http.StatusForbidden, errors.New("gesture is disabled or Runner control token is inactive"))
		return
	}
	if err := a.explorer.RunAdvancedGesture(r.Context(), state.Package, request.Activity, request.Kind); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}
