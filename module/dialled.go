package module

import "context"

// dialledKey is the context key of the dialled number.
type dialledKey struct{}

// WithDialled returns a context that holds the dialled number. The
// dialplan calls it before it runs the app of a route.
//
//   - ctx: the parent context.
//   - number: the number that the caller dialled (the route destination).
func WithDialled(ctx context.Context, number string) context.Context {
	return context.WithValue(ctx, dialledKey{}, number)
}

// Dialled returns the number that the caller dialled, or "" if ctx
// does not hold one. After a Goto, it is the number in the new context.
//
//   - ctx: the context that the app got in Run.
func Dialled(ctx context.Context) string {
	s, _ := ctx.Value(dialledKey{}).(string)
	return s
}
