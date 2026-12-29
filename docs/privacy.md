# Privacy policy: Attention console app

This policy covers the Attention console: the web app at
https://rtrtarun.github.io/agentic-notification/console/ and the same app when you install it
from an app store or add it to your home screen. It was last changed on 29 December 2026.

## Short version
- The demo uses sample data. It sends nothing and saves nothing on a server.
- The app has no ads, no analytics and no tracking. It loads no code or fonts from other sites.
- When you sign in, the app talks only to the notification service that you connect it to.

## What the app keeps on your device
The app keeps these values in your browser storage. They do not leave your device.

| Key | What it holds | Where |
|---|---|---|
| `attention.theme` | Your colour theme | Local storage |
| `attention.locale` | Your language | Local storage |
| `attention.sidebar.collapsed` | If the side menu is open or closed | Local storage |
| `attention.settings` | The service address, and an API key if you type one | Session storage. The browser deletes it when you close the tab or app |
| `attention.read` | Old read marks from earlier versions. The app sends them to your service one time, then deletes them | Local storage |

To delete all of them, clear the site data for the app in your browser or phone settings, or
uninstall the app.

## When you connect a service
If you select **Connect your service** and sign in, the app sends your email address, your
password and your actions to that notification service. The service keeps a session cookie in
your browser. The session ends after twelve hours or when you sign out.

The person who runs that service controls the data on it: your account, events, notifications and
audit records. By default the app connects to the project's own test service. Only accounts that
the project owner made can sign in to it. If you run your own service, you control its data. See
[Deployment](deployment.md) and the [threat model](THREAT_MODEL.md).

## Copies hosted for you
You can run your own copy of the service (see "Use it with your own events" in the README). Then
only you hold its data. You can also ask the project owner (GitHub user `rtrtarun`) to host a copy for you.
For a hosted copy:

- Your copy has its own service and its own database. No other customer's copy uses them.
- The service runs on Render and the database on Neon, on the owner's accounts.
- The owner runs the servers, so the owner can see the data in your copy: accounts, events,
  notifications and audit records. The owner uses it only to run and fix your copy.
- Your first admin account uses your email address.
- Ask the owner to delete your copy and its database at any time. Both are then deleted.

## Hosting
GitHub Pages serves the app. GitHub can log your IP address and browser details when you load the
page. See the [GitHub privacy statement](https://docs.github.com/site-policy/privacy-policies/github-general-privacy-statement).

## Children
The app is a tool for software teams. It is not made for children.

## Changes and contact
Changes to this policy are recorded in the [changelog](CHANGELOG.md). For questions, open an issue
at https://github.com/rtrtarun/agentic-notification/issues.
