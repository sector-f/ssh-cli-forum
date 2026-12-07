// Package service holds the forum's rules: who may do what, and what counts as
// valid input. It knows nothing about SSH or the terminal.
//
// The server creates one Forum. Each connection gets its own Session, which acts
// as one member. Every Session method reloads that member's account first, so a
// suspension takes effect on the next call. The service reads and writes data
// through the Store interface, which the sqlite package implements.
//
// The Hub keeps live room presence (who is standing in a room, and what they
// say there) in memory and never stores it.
package service
