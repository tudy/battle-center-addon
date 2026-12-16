// Package mirror keeps a live copy of Home Assistant's states, fed by its websocket, and writes the lines of the
// house recording (contract/home, "The recording"). It talks to the Supervisor inside the add-on, or to a fake on
// 127.0.0.1 in tests.
package mirror
