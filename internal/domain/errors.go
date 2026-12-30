// Package domain holds the types and rules of Firstline. It does no I/O and
// imports nothing else from this module.
package domain

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrNotFound  = errors.New("not found")
	ErrConflict  = errors.New("conflict")
	ErrForbidden = errors.New("forbidden")
	// ErrSignInAgain means that the sign-in is too old for this, and a new one would do.
	ErrSignInAgain = fmt.Errorf("%w: it needs a recent sign-in", ErrForbidden)
	// ErrManaged means the object comes from config files and can't be edited here.
	ErrManaged = fmt.Errorf("%w: managed by config files", ErrConflict)
)

// InvalidError is a validation failure on one field.
type InvalidError struct {
	Field   string
	Message string
}

func (e *InvalidError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return e.Field + ": " + e.Message
}

// ConflictError is an ErrConflict with a reason a person can act on.
type ConflictError struct{ Message string }

func (e *ConflictError) Error() string { return e.Message }
func (e *ConflictError) Unwrap() error { return ErrConflict }

// UnknownKindError is about stored data or a file that names an integration this version of
// Firstline doesn't have, for example after a downgrade or without the plugin that had it.
type UnknownKindError struct {
	// Field is the setting that names it. Kind is empty when it isn't named, only needed.
	Field, What, Kind string
	// ID is the item that names it, when the setting is a list.
	ID string
	// There has the kinds that there are, for whoever is choosing one.
	There string
}

func (e *UnknownKindError) Error() string {
	if e.Kind == "" {
		return "this version of Firstline has no " + e.What
	}
	// Only what a plugin brings has a dot in its kind, so another version wouldn't help.
	if strings.Contains(e.Kind, ".") {
		return fmt.Sprintf("no plugin here has the %s %q", e.What, e.Kind)
	}
	return fmt.Sprintf("this version of Firstline has no %s called %q", e.What, e.Kind)
}

// Unwrap makes it a mistake wherever somebody enters it.
func (e *UnknownKindError) Unwrap() error {
	return &InvalidError{Field: e.Field, Message: e.Error() + choose(e.There)}
}

// UnknownKind says that there's no integration of the kind somebody named, or that they named none.
// there has the kinds to choose from.
func UnknownKind(what, kind string, there []string) error {
	list := strings.Join(there, ", ")
	if kind == "" {
		return Invalid("kind", "is required%s", choose(list))
	}
	return &UnknownKindError{Field: "kind", What: what, Kind: kind, There: list}
}

func choose(there string) string {
	if there == "" {
		return ""
	}
	return ". Choose one of these: " + there
}

// Conflict reports that the state of something doesn't allow a change, and why.
func Conflict(format string, args ...any) error {
	return &ConflictError{Message: fmt.Sprintf(format, args...)}
}

// Invalid reports a validation failure on field.
func Invalid(field, format string, args ...any) error {
	return &InvalidError{Field: field, Message: fmt.Sprintf(format, args...)}
}
