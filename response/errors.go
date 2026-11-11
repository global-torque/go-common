package response

import (
	"errors"
)

var (
	//nolint:errname,err113,gochecknoglobals // Preserve the established exported default error contract.
	DefaultErrBadRequest = NewError(
		errors.New("bad request"), StatusBadRequest, MsgBadRequest,
	)
	//nolint:errname,err113,gochecknoglobals // Preserve the established exported default error contract.
	DefaultErrUnauthorized = NewError(
		errors.New("unauthorized"), StatusUnauthorized, MsgUnauthorized,
	)
	//nolint:errname,err113,gochecknoglobals // Preserve the established exported default error contract.
	DefaultErrNotFound = NewError(
		errors.New("not found"), StatusNotFound, MsgNotFound,
	)
	//nolint:errname,err113,gochecknoglobals // Preserve the established exported default error contract.
	DefaultErrInternalError = NewError(
		errors.New("internal error"), StatusInternalError, MsgInternalErr,
	)
)

func ErrBadRequest(err error) *Error {
	return NewError(err, StatusBadRequest, SingleErrorMessage(errorText(err)))
}

func ErrUnauthorized(err error) *Error {
	return NewError(err, StatusUnauthorized, SingleErrorMessage(errorText(err)))
}

func ErrInternalError(err error) *Error {
	return NewError(err, StatusInternalError, SingleErrorMessage(errorText(err)))
}

func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}
