// Package delivery orders investigation, durable resolution and publication.
// All callbacks execute outside each other's transactions. The outbox must
// recheck revision, target and cancellation before enqueueing a visible reply.
package delivery

import "context"

type Decision interface{ Validate() error }
type Pipeline[P any, D Decision] struct {
	Execute func(context.Context) (P, *D, error)
	Check   func(context.Context, P) error
	Resolve func(context.Context, P) (D, error)
	Save    func(context.Context, P, D) error
	Outbox  func(context.Context, P, D) error
	Fail    func(context.Context, P, error) error
}

func (p Pipeline[P, D]) Run(ctx context.Context) error {
	packet, decision, err := p.Execute(ctx)
	if err != nil {
		return err
	}
	fail := func(err error) error { return p.Fail(ctx, packet, err) }
	if err = p.Check(ctx, packet); err != nil {
		return fail(err)
	}
	if decision == nil {
		value, err := p.Resolve(ctx, packet)
		if err != nil {
			return fail(err)
		}
		if err = value.Validate(); err != nil {
			return fail(err)
		}
		if err = p.Save(ctx, packet, value); err != nil {
			return fail(err)
		}
		decision = &value
	} else if err = (*decision).Validate(); err != nil {
		return fail(err)
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	if err := p.Outbox(ctx, packet, *decision); err != nil {
		return fail(err)
	}
	return nil
}
