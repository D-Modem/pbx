package sip

// ChatHook gets the chat of D-PBX for a bridge to other chat networks,
// for example Matrix or XMPP (system/chatbridge). The methods must not
// block: the SIP channel calls them while it sends the messages.
type ChatHook interface {
	// RoomText tells that a user sent a message to a chat room.
	//
	//   - room: the room, as Config.ChatRooms names it.
	//   - user, name: the sender and its display name (can be empty).
	//   - text: the message, without the name of the sender.
	RoomText(room, user, name, text string)
	// Presence tells that the status of a user can have changed. Read
	// the status with Status.
	Presence(user string)
}

// chatHookBox holds a ChatHook for an atomic.Pointer.
type chatHookBox struct{ ChatHook }

// SetChatHook sets the bridge that gets the room messages and the
// status changes; nil removes it.
func (c *Channel) SetChatHook(h ChatHook) {
	if h == nil {
		c.chatHook.Store(nil)
		return
	}
	c.chatHook.Store(&chatHookBox{h})
}

// ChatRooms returns the names of the chat rooms, as Config.ChatRooms
// names them.
func (c *Channel) ChatRooms() []string {
	out := make([]string, 0, len(c.cfg.ChatRooms))
	for room := range c.cfg.ChatRooms {
		out = append(out, room)
	}
	return out
}
