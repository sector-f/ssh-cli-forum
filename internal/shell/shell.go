// Package shell is the command line a member uses once connected: the prompt,
// the commands, tab completion, and the virtual filesystem of boards, threads,
// rooms and members that cd, ls and show move around in.
//
// Run serves one connection. Every command calls into a service.Session, which
// decides what the member may do; the shell only hides commands they can't use.
package shell
