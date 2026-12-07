// Package service holds the forum's rules: who may do what, and what counts as
// valid input. It knows nothing about SSH or the terminal.
//
// A Forum is created once per server. Each connection gets its own Session,
// which acts as one member; every Session method reloads that member's account
// first, so a suspension takes effect on the next call. Data is read and written
// through the Store interface, which the sqlite package implements.
//
// Live room presence (who is standing in a room, and what they say there) is
// kept in memory by the Hub and is never stored.
package service
