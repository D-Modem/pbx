package sip

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

// dialogCache keeps the dialogs of one endpoint: the calls that D-PBX
// answered and the calls that it made. It is the sipgo dialog cache
// with one difference: on a WebSocket endpoint, the requests in a
// dialog go to the connection of the far end (RewriteContact). A
// browser gives a Contact with a host that cannot be reached, for
// example "df7jal23ls0d.invalid" (RFC 7118 section 5).
type dialogCache struct {
	ua  atomic.Pointer[sipgo.DialogUA] // a new public address replaces it
	srv sync.Map                       // dialog ID to *sipgo.DialogServerSession
	cli sync.Map                       // dialog ID to *sipgo.DialogClientSession
}

// newDialogCache makes the dialog cache of an endpoint.
//
//   - client: the SIP client of the endpoint.
//   - contact: the Contact of D-PBX in the dialogs.
//   - rewrite: send the requests in a dialog to the source address of
//     the far end, not to its Contact.
func newDialogCache(client *sipgo.Client, contact sip.ContactHeader, rewrite bool) *dialogCache {
	d := &dialogCache{}
	d.ua.Store(&sipgo.DialogUA{Client: client, ContactHDR: contact, RewriteContact: rewrite})
	return d
}

// setContact sets the Contact of the new dialogs, after the public
// address changed. The dialogs that exist keep their Contact.
func (d *dialogCache) setContact(contact sip.ContactHeader) {
	ua := *d.ua.Load()
	ua.ContactHDR = contact
	d.ua.Store(&ua)
}

// ReadInvite makes the dialog of an incoming INVITE. The dialog leaves
// the cache when it ends.
//
//   - contact: the Contact of the responses; nil for the Contact of
//     the endpoint.
func (d *dialogCache) ReadInvite(req *sip.Request, tx sip.ServerTransaction, contact *sip.ContactHeader) (*sipgo.DialogServerSession, error) {
	ua := d.ua.Load()
	if contact != nil {
		with := *ua
		with.ContactHDR = *contact
		ua = &with
	}
	dlg, err := ua.ReadInvite(req, tx)
	if err != nil {
		return nil, err
	}
	id := dlg.ID
	d.srv.Store(id, dlg)
	context.AfterFunc(dlg.Context(), func() { d.srv.Delete(id) })
	return dlg, nil
}

// WriteInvite sends an INVITE. The dialog enters the cache when it is
// established and leaves it when it ends.
func (d *dialogCache) WriteInvite(ctx context.Context, req *sip.Request) (*sipgo.DialogClientSession, error) {
	dlg, err := d.ua.Load().WriteInvite(ctx, req)
	if err != nil {
		return nil, err
	}
	dlg.OnState(func(s sip.DialogState) {
		if s == sip.DialogStateEstablished {
			id := dlg.ID
			d.cli.Store(id, dlg)
			context.AfterFunc(dlg.Context(), func() { d.cli.Delete(id) })
		}
	})
	return dlg, nil
}

// ReadAck gives an ACK to the dialog of an incoming call.
func (d *dialogCache) ReadAck(req *sip.Request, tx sip.ServerTransaction) error {
	dlg, err := d.server(req)
	if err != nil {
		return err
	}
	return dlg.ReadAck(req, tx)
}

// ReadBye gives a BYE to its dialog: an incoming call, or else a call
// that D-PBX made.
func (d *dialogCache) ReadBye(req *sip.Request, tx sip.ServerTransaction) error {
	if dlg, err := d.server(req); err == nil {
		return dlg.ReadBye(req, tx)
	}
	id, err := sip.DialogIDFromRequestUAC(req)
	if err != nil {
		return sipgo.ErrDialogOutsideDialog
	}
	v, ok := d.cli.Load(id)
	if !ok {
		return sipgo.ErrDialogDoesNotExists
	}
	return v.(*sipgo.DialogClientSession).ReadBye(req, tx)
}

// server returns the dialog of a request in an incoming call.
func (d *dialogCache) server(req *sip.Request) (*sipgo.DialogServerSession, error) {
	id, err := sip.DialogIDFromRequestUAS(req)
	if err != nil {
		return nil, sipgo.ErrDialogOutsideDialog
	}
	v, ok := d.srv.Load(id)
	if !ok {
		return nil, sipgo.ErrDialogDoesNotExists
	}
	return v.(*sipgo.DialogServerSession), nil
}
