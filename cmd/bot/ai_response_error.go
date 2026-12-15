package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Never expose raw upstream messages, prompt fragments or provider credentials.
type aiResponseError struct {
	Status int
	Code   string
	Quota  *aiQuotaSnapshot
}

func (e *aiResponseError) Error() string {
	return fmt.Sprintf("AI status %d code=%s", e.Status, e.Code)
}
func (e *aiResponseError) UserMessage() string {
	switch e.Code {
	case "MONTHLY_TOKEN_QUOTA_EXCEEDED":
		if e.Quota != nil {
			return fmt.Sprintf("A cota mensal de tokens do aplicativo Ciatto Bot foi atingida (limite: %d tokens; renovação: %s UTC). O trabalho foi preservado. Esse limite é separado do saldo OpenAI e precisa ser revisado pelo operador.", e.Quota.Policy.MonthlyTokens, e.Quota.MonthResetsAt.UTC().Format("02/01/2006 15:04"))
		}
		return "A cota mensal de tokens do Ciatto AI para este aplicativo foi atingida. O trabalho foi preservado; reduzir o preço do modelo não libera essa cota. É necessário revisar o limite do aplicativo ou aguardar a renovação."
	case "DAILY_BUDGET_EXCEEDED":
		return "O orçamento diário do Ciatto AI para este aplicativo foi atingido. O trabalho foi preservado; aguarde a renovação ou revise o orçamento configurado."
	case "RATE_LIMITED":
		return "O Ciatto AI limitou temporariamente a frequência de chamadas. O trabalho foi preservado; aguarde antes de retomar."
	default:
		return "O Ciatto AI não conseguiu atender esta chamada. O trabalho foi preservado e nenhuma ação externa será repetida automaticamente."
	}
}
func readAIResponseError(resp *http.Response) error {
	e := &aiResponseError{Status: resp.StatusCode, Code: "AI_REQUEST_FAILED"}
	var wire struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&wire) == nil {
		switch wire.Error.Code {
		case "MONTHLY_TOKEN_QUOTA_EXCEEDED", "DAILY_BUDGET_EXCEEDED", "RATE_LIMITED":
			e.Code = wire.Error.Code
		}
	}
	return e
}
func isAIQuotaError(err error) bool {
	var e *aiResponseError
	return errors.As(err, &e) && (e.Code == "MONTHLY_TOKEN_QUOTA_EXCEEDED" || e.Code == "DAILY_BUDGET_EXCEEDED" || e.Code == "RATE_LIMITED")
}
