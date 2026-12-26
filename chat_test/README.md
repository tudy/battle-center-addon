# Chat test

A throwaway Home Assistant add-on. It links to Google Messages the way a computer does and shows **one** chat in full, to
find out whether that connection lasts. It is not the TudiTek Hub and shares nothing with it.

- **Holds a Google sign-in.** That sign-in opens the whole Google account, not only texts. It is kept in the add-on's own
  folder, left out of backups, and deleted on "Sign out" or when Google ends it. Uninstall the add-on when the test ends.
- **Unofficial.** It uses [libgm](https://github.com/mautrix/gmessages), which speaks to Google in a way Google does not
  document or allow. Google can block it, or act on the account.
- **One chat.** Messages stay in memory, only for the chosen chat. The diary keeps times and kinds ("Read by RCS"), no text.
- **No open port.** The page opens only inside Home Assistant, for its administrators.
- **Sends only what is typed on the page,** once, never by itself. Nothing is marked as read unless the button is pressed.

Sign in, on a PC: `HA_URL=... HA_TOKEN_FILE=... node pc/login.mjs go`. A clean Chrome window opens, and closes itself afterwards.

Test: `go test ./...` and `CHROME=<browser> node --test pc/login.test.mjs`. Look at it with a pretend phone:
`DEMO=127.0.0.1:8099 go test -run Demo -timeout 0 .`

License: AGPL-3.0-or-later, like libgm (`LICENSE`).
