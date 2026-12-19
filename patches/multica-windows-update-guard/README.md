# Windows desktop update guard

This patch keeps the Windows desktop app on its installed build. The production entry point enables the guard only on Windows. It disables background checks, downloads, install-on-quit, the manual check and download IPC handlers, and the install IPC handler. It also persists `automaticUpdates: false` while retaining the other updater preferences. Other desktop platforms keep their existing update behavior.

## Port to a later desktop release

The portable source patch is `patches/multica-windows-update-guard/windows-update-guard-0.17.0.patch`. Apply it from the repository root with `git apply --3way patches/multica-windows-update-guard/windows-update-guard-0.17.0.patch`. If upstream changed the updater, carry the same policy through `apps/desktop/src/main/index.ts` and every updater entry point in `apps/desktop/src/main/updater.ts`, then update the focused updater test. Keep the guard enabled only for the Windows production build.

Build the desktop bundle and repackage the Windows app from `apps/desktop` with `pnpm exec electron-vite build` followed by `pnpm exec electron-builder --dir --win --x64 --publish never`. Install the resulting `dist/win-unpacked/resources/app.asar` only after confirming the local daemon reports zero active tasks and the app has exited normally.

## Verify and roll back

Run `pnpm --filter @multica/desktop exec vitest run src/main/updater.test.ts`. Then start the packaged app and verify the persisted preference is false, a manual check reports that updates are disabled, and no downloaded update can be installed when the app quits.

Before deploying, save the existing installed `resources/app.asar` and `updater-preferences.json`. To roll back, restore both files from that backup and start the app normally.
