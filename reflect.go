package gloo

import (
	"context"
	"reflect"
	"strings"
)

// reflectVisitor consumes one reflected stream value (a Try's Value field).
type reflectVisitor func(value reflect.Value) error

// drainReflected receives each item from a reflected stream channel, passing
// successful values to visit. On the first error (stream or visit) it discards
// the upstream (stop + drain) so the producer goroutine can finish, then returns.
func drainReflected(streamVal, chVal reflect.Value, visit reflectVisitor) error {
	for {
		val, ok := chVal.Recv()
		if !ok {
			return nil
		}
		if err := visitReflected(val, visit); err != nil {
			discardStream(streamVal)
			return err
		}
	}
}

// visitReflected returns the item's stream error, or the result of visit.
func visitReflected(val reflect.Value, visit reflectVisitor) error {
	if errField := val.FieldByName("Error"); !errField.IsNil() {
		return errField.Interface().(error)
	}
	return visit(val.FieldByName("Value"))
}

// callReflected adapts a reflected func(T) error into a reflectVisitor.
func callReflected(fnVal reflect.Value) reflectVisitor {
	return func(value reflect.Value) error {
		return errorFromReflect(fnVal.Call([]reflect.Value{value})[0])
	}
}

// errorFromReflect converts a reflected error-interface value to error, or nil.
func errorFromReflect(v reflect.Value) error {
	if v.IsNil() {
		return nil
	}
	return v.Interface().(error)
}

// methodName names a reflected method the fluent builder looks up on a stage.
type methodName string

// methodOf returns v's method of the given name, reporting false when v has no
// receiver to call it on: a nil interface, or a nil pointer (whose value
// methods would panic when the reflected call unwraps the receiver).
func methodOf(v any, name methodName) (reflect.Value, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() || (rv.Kind() == reflect.Pointer && rv.IsNil()) {
		return reflect.Value{}, false
	}
	m := rv.MethodByName(string(name))
	return m, m.IsValid()
}

// isStreamType reports whether t is an instantiation of Stream[T]. The fluent
// builder requires it of every reflected Stream/Execute return, so a
// type that is not a Stream is an error of the build and not a panic of the
// terminal that calls Chan or Discard on it.
func isStreamType(t reflect.Type) bool {
	return t.PkgPath() == streamPkgPath && strings.HasPrefix(t.Name(), "Stream[")
}

// sourceOutType validates that source implements Source and returns the element
// type its Stream method produces.
func sourceOutType(source any) (reflect.Type, error) {
	m, ok := methodOf(source, "Stream")
	if !ok {
		return nil, ErrNotSource
	}
	mt := m.Type()
	if mt.NumIn() != 1 || mt.NumOut() != 1 || mt.In(0) != contextType || !isStreamType(mt.Out(0)) {
		return nil, ErrNotSource
	}
	return mt.Out(0), nil
}

// commandOutType validates that cmd implements Command accepting in, and returns
// the element type it produces.
func commandOutType(cmd any, in reflect.Type) (reflect.Type, error) {
	m, ok := methodOf(cmd, "Execute")
	if !ok {
		return nil, ErrNotCommand
	}
	mt := m.Type()
	if mt.NumIn() != 2 || mt.NumOut() != 1 || mt.In(0) != contextType || !isStreamType(mt.Out(0)) {
		return nil, ErrNotCommand
	}
	if !in.AssignableTo(mt.In(1)) {
		return nil, mismatch(ErrStageTypeMismatch, mt.In(1), in)
	}
	return mt.Out(0), nil
}

// sinkMethod validates that sink implements Sink and returns its bound Consume
// method and the element type it accepts.
func sinkMethod(sink any) (reflect.Value, reflect.Type, error) {
	m, ok := methodOf(sink, "Consume")
	if !ok {
		return reflect.Value{}, nil, ErrNotSink
	}
	mt := m.Type()
	if mt.NumIn() != 2 || mt.NumOut() != 2 || mt.Out(1) != errorType || mt.In(0) != contextType {
		return reflect.Value{}, nil, ErrNotSink
	}
	return m, mt.In(1), nil
}

// requireForEachFunc returns nil iff fnType is func(T) error accepting elem.
func requireForEachFunc(fnType, elem reflect.Type) error {
	if !isForEachFunc(fnType) {
		return ErrNotForEachFunc
	}
	if !elem.AssignableTo(fnType.In(0)) {
		return mismatch(ErrStageTypeMismatch, fnType.In(0), elem)
	}
	return nil
}

func isForEachFunc(t reflect.Type) bool {
	return t.Kind() == reflect.Func && t.NumIn() == 1 && t.NumOut() == 1 && t.Out(0) == errorType
}

// mismatch wraps a type-mismatch sentinel with the expected and actual types.
func mismatch(sentinel Error, want, got reflect.Type) error {
	return sentinel.With(nil, "stage expects", want.String(), "but upstream produces", got.String())
}

// errorType is the reflect.Type of the error interface; contextType is the
// reflect.Type of context.Context; streamPkgPath locates Stream[T]
// instantiations. All are used to validate that reflected command/sink/source
// signatures have the expected shapes.
var (
	errorType     = reflect.TypeFor[error]()
	contextType   = reflect.TypeFor[context.Context]()
	streamPkgPath = reflect.TypeFor[Stream[int]]().PkgPath()
)

// streamChan returns the underlying channel of a Stream[T] reflect value by
// calling its Chan method. The caller has already validated, via the build
// pipeline, that streamVal is a Stream — so no shape check is needed here.
func streamChan(streamVal reflect.Value) reflect.Value {
	return streamVal.MethodByName("Chan").Call(nil)[0]
}

// discardStream calls Discard (stop + drain) on a Stream[T] reflect value, the
// safe way to abandon a stream when a terminal returns early.
func discardStream(streamVal reflect.Value) {
	if m := streamVal.MethodByName("Discard"); m.IsValid() {
		m.Call(nil)
	}
}

// elementType extracts the element type T from a Stream[T] reflect.Type by
// inspecting the return type of its Chan method (<-chan rill.Try[T]). streamType
// is a validated Stream type, so both lookups find their target.
func elementType(streamType reflect.Type) reflect.Type {
	m, _ := streamType.MethodByName("Chan")
	field, _ := m.Type.Out(0).Elem().FieldByName("Value") // rill.Try[T].Value
	return field.Type
}

// tryValueType returns the element type T of a Stream[T]'s channel (a channel of
// rill.Try[T]) given its reflect.Value.
func tryValueType(chVal reflect.Value) reflect.Type {
	field, _ := chVal.Type().Elem().FieldByName("Value")
	return field.Type
}
