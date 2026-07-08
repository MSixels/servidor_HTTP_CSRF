package handler

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/csrf"
)

// csrfTokenResponse e o corpo de GET /csrf-token.
type csrfTokenResponse struct {
	CSRFToken string `json:"csrf_token"`
}

// GetCSRFToken devolve o token mascarado da sessao corrente.
//
// O gorilla/csrf so popula o token no contexto se o middleware csrf.Protect
// envolver esta rota. Na mesma resposta, o middleware envia o cookie
// "_gorilla_csrf" -- o cliente precisa guardar esse cookie E reenviar o token
// no header "X-CSRF-Token"; a validacao compara os dois.
func (h *Handler) GetCSRFToken(w http.ResponseWriter, r *http.Request) {
	token := csrf.Token(r)
	if token == "" {
		h.logger.ErrorContext(r.Context(), "csrf.Token vazio: middleware csrf.Protect nao aplicado a esta rota")
		h.writeError(w, r, http.StatusInternalServerError, "erro interno do servidor")
		return
	}

	// Conveniencia para clientes que preferem ler o header.
	w.Header().Set("X-CSRF-Token", token)
	h.writeJSON(w, r, http.StatusOK, csrfTokenResponse{CSRFToken: token})
}

// CSRFErrorHandler substitui a resposta padrao do gorilla/csrf (texto puro)
// por um 403 em JSON, mantendo o contrato "toda resposta e JSON".
//
// csrf.FailureReason(r) expoe a causa real (ErrNoToken, ErrBadToken,
// ErrNoReferer...). Ela vai para o log; o cliente recebe apenas 403.
func CSRFErrorHandler(logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reason := csrf.FailureReason(r)

		logger.WarnContext(r.Context(), "requisicao rejeitada pela protecao CSRF",
			slog.String("motivo", reasonText(reason)),
			slog.String("metodo", r.Method),
			slog.String("rota", r.URL.Path),
			slog.String("request_id", middleware.GetReqID(r.Context())),
		)

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"token CSRF ausente ou invalido"}` + "\n"))
	})
}

func reasonText(err error) string {
	if err == nil {
		return "desconhecido"
	}
	return err.Error()
}
