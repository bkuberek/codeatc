# X167 The console installs on Android as a real app

Branch `fix/x167-android-webapk`. Specs: notifications.md ("Installed app"), console-api.md ("Web UI").

## Scope

An owner's push alerts on Android showed "Chrome" and Chrome's icon, and Recents showed Chrome's icon, because the console had been added as a Chrome shortcut, not installed as an app. The first guess was that Google's WebAPK server could not reach a console that answers only its owner on a tailnet, so Chrome fell back to a shortcut. That guess was wrong. On an Android phone, choosing **Install** in Chrome's sheet gave a real WebAPK for a tailnet-only console: its alerts, launcher icon and Recents entry show CodeATC's name and icon. The earlier install had used **Create shortcut**.

This task changes no access rule. It adds install guidance:

- The Web Push devices panel in Settings tells the owner to choose Install in Chrome's menu, not Create shortcut, because a shortcut's alerts show as Chrome. It also says to open the installed app, sign in if asked, and enable the device again from the app.
- The Tailscale fleet guide (`docs/deployments/fleet-tailscale.md`) gets an "On a phone" section with the same steps. It also explains Chrome's own "Tap to copy the URL for this app" notification, which appears while the app is open.
- notifications.md and console-api.md describe Chrome's current menu: "Install and create shortcut" opens a sheet with "Install" (a WebAPK) and "Create shortcut" ("Shortcuts open in Chrome"). They also explain why a private host still gets a WebAPK.

## Decisions

- **No access change.** Chromium's source shows why the WebAPK server needs nothing from the console. Chrome sends it the manifest URL, the parsed manifest fields, and the bytes of the primary, splash and shortcut icons. Chrome fetched those icons itself, with the owner's identity. Other icons are sent as a URL and a hash only. See `components/webapps/browser/android/webapk/webapk_proto_builder.cc` (`AddWebApkIcon` sets `image_data`) and the `Image` message in `components/webapk/webapk.proto`. When the server refuses, `chrome/browser/android/webapk/webapk_install_service.cc` either shows an install-failed alert or falls back to a shortcut, depending on a feature flag. So `/ui/brand/` stays behind the access provider, as security.md says.
- **The guidance sits where the owner enables alerts.** That is the devices panel, plus the deployment guide for a tailnet fleet. The local install is reachable only from the console machine, so its guide has no phone section.

## Tests

- `node --test web/app/small-fixes.test.js`: the new test draws the devices panel and checks the Android guidance. It fails on the base (`origin/main`, eb67c831), where the note has no Android line, and passes with the change.
- `node --test web/app/*.test.js`: 561 pass, 1 fail. The failure is `schedules.test.js` "the timing in words, with the expression or the date under it". It depends on the date and fails on the base too: since the year turned, a date in December 2026 carries its year.
- `make hygiene` passes.

## Not done

- The `schedules.test.js` failure that comes from the year turning belongs to another task.
