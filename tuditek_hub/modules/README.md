# Modules

One folder per module, always the same shape:

- `module.go`: the module's data and rules
- `cards.go`: the cards it sends to the apps
- `actions.go`: what it accepts; each action is marked safe or desk-only
- `module_test.go`: its tests

A module reaches the hub only through `core/` (store, sync, feed). It never writes another module's files.
