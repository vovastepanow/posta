# Public accounts (posta.rocks)

Set `POSTA_PUBLIC_URL=https://posta.rocks` in the server configuration and terminate TLS at the reverse proxy. Forward the original Host and append the actual client IP to X-Forwarded-For; do not serve the checkout or private data directly. The Go service should listen only on loopback. Existing `admin:owners` user IDs retain administrator rights; a new account is never promoted automatically.

The registration switch is in Administration → Users. New registrations are enabled by default, but an explicitly stored disabled setting remains respected. The public application offers an explicit time-limited guest session with a server-side allowlist. Crawling a page or checking auth status never creates a guest. Connecting accounts, publishing and sensitive changes require a registered identity. Guest registration upgrades the existing profile and rotates its session. Password registration uses the existing users and sessions tables; passwords are bcrypt hashes and cookies contain random tokens only. Sessions expire after 30 days or 14 days of inactivity. Telegram/VK remain optional, dependent on server configuration.

## Owner setup (server operator only)

From the application directory, using the same environment and database as the running service:

- `bin/posta owner` lists existing owner IDs.
- For an existing owner with no usable password, `bin/posta user-password <owner-id> <login>` sets a new generated password; keep it private and change it in the account screen. Do not send it over chat.
- If no owner exists, register your own account, then run `bin/posta owner <login>` locally on the server to grant rights. No public admin bootstrap or shared default password exists.

Email/phone verification, email password recovery and MFA are not implemented. Until a verified recovery channel exists, password recovery requires the trusted server operator or a previously linked supported identity. The reverse proxy should also rate-limit public authentication endpoints and prevent direct access to private files.

For a new administrator, `bin/posta owner-create <login>` creates the account and assigns the owner role in one transaction. It refuses to overwrite an existing login and prints a fresh random password only in the local terminal. If you already have a profile, use the existing owner command instead. Never grant ownership by a public signup name or expose a bootstrap URL.

The public launch migration 0047 explicitly enables registration once, preserving other admin settings. Subsequent administrator changes are respected. The same modal opens from the public landing and guest sidebar. Telegram is an optional passwordless registration method: the first verified Telegram ID creates an identity, subsequent logins use that ID, not a mutable username. The login bot must be configured in the database with a valid token and username; the interface reports if it is unavailable. Use a dedicated BotFather bot with no webhook when using the polling implementation. No bot token is shipped in JavaScript or Git.

The owner can configure a dedicated login bot without a terminal in Administration → Users → Telegram login. Paste the token directly into the HTTPS form. Posta verifies getMe and getWebhookInfo, saves only encrypted credentials, and never returns the token to the browser. Existing webhook bots are rejected, not modified. A new bot must be created with BotFather by the owner; Git deployments cannot issue Telegram tokens.

Official Telegram OIDC supersedes the chat-based bot flow in the UI. Set up Login Widget in BotFather with allowed origin https://posta.rocks and redirect https://posta.rocks/index.php?action=telegram_oidc_callback. Use default RS256, Client ID and Client Secret in Administration → Users. VK ID uses the existing VK_CLIENT_ID and configured redirect URI. Both use server-side PKCE and browser-bound state, and create accounts on first verified login if registration is enabled. No provider password or message permission is required.

Guest and ordinary users share the collector, search, source selection, content import, media tools and ordinary operation budgets. Guests cannot send or schedule posts, create publishing API tokens, pay, or mutate shared registry/admin settings. Guest votes are personal and do not influence shared reputation. Guest sessions last up to 30 days; account registration remains required for durable cross-device identity. Read-only Telegram account connection is allowed to support media downloads, while sending remains blocked at the route gate.

VK ID can also be configured in Administration → Users with the public application ID when no environment ID is supplied. The UI displays the registered callback URL. Existing environment settings take priority. Neither login requests access to publish on behalf of the user. A separate social publishing connection remains necessary.

The current public login modal mounts the official Telegram JavaScript Login SDK and VK ID OneTap SDK. Telegram popup login requires only a registered numeric Client ID (POSTA_TELEGRAM_LOGIN_CLIENT_ID or saved owner configuration); the nonce is server-issued, browser-session-bound and consumed once, and the JWT is verified server-side. The legacy manual redirect endpoint is retained for compatibility but is not used by the modal. VK uses server-generated PKCE and state. No admin panel is part of the end-user login flow. Provider setup (registered domain and IDs) cannot be performed by an ordinary site user.
