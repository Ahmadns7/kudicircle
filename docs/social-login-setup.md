# Social sign-in setup (Google, GitHub, Facebook, X)

KudiCircle supports "Continue with Google / GitHub / Facebook / X" on the
sign-in and sign-up screens, plus account linking in
**Settings → Security → Connected accounts**.

The code is already deployed. Each provider stays hidden until you create
an OAuth app with that provider and put its **client ID** and **client
secret** in the server environment. Do them one at a time — each takes
about 5 minutes. Start with Google and GitHub (most users, easiest);
Facebook and X need app review before the public can use them (see notes).

> **Never paste a client secret into chat, email, or GitHub.** Secrets go
> only into the VM environment file described in step 2, typed by you
> directly on the VM.

Callback URLs (paste exactly, one per provider):

| Provider | Callback / redirect URL |
| --- | --- |
| Google | `https://kudicircle.qd.je/api/auth/oauth/google/callback` |
| GitHub | `https://kudicircle.qd.je/api/auth/oauth/github/callback` |
| Facebook | `https://kudicircle.qd.je/api/auth/oauth/facebook/callback` |
| X | `https://kudicircle.qd.je/api/auth/oauth/x/callback` |

You can also see these live in **More → Master panel → Site → Social
sign-in**, with each provider's live/not-configured status.

## 1. Create the OAuth apps

### Google (Gmail)

1. Go to <https://console.cloud.google.com/> and create/select a project
   (e.g. "KudiCircle").
2. **APIs & Services → OAuth consent screen**: choose **External**, app
   name `KudiCircle`, your email as support/developer contact. Add scopes
   `openid`, `email`, `profile` if asked. Publish the app (or add test
   users while it is in Testing mode — only listed testers can sign in
   until published).
3. **APIs & Services → Credentials → Create credentials → OAuth client
   ID** → type **Web application**, name `KudiCircle`.
4. Authorized redirect URI: the Google callback URL above.
5. Copy the **Client ID** and **Client secret**.

### GitHub

1. Go to <https://github.com/settings/developers> → **OAuth Apps → New
   OAuth App**.
2. Application name `KudiCircle`, Homepage URL
   `https://kudicircle.qd.je`, Authorization callback URL: the GitHub
   callback URL above.
3. Register, then **Generate a new client secret**. Copy the **Client
   ID** and **Client secret**.

### Facebook

1. Go to <https://developers.facebook.com/apps/> → **Create app** →
   use case "Authenticate and request data from users with Facebook
   Login".
2. Add the **Facebook Login** product → Settings: Valid OAuth Redirect
   URI = the Facebook callback URL above.
3. **Settings → Basic**: copy **App ID** (= client ID) and **App
   secret** (= client secret).
4. Note: until Meta approves the app in **App Review** (public_profile +
   email), only you and listed testers can sign in. Switch the app to
   **Live** mode after review.

### X (Twitter)

1. Go to <https://developer.x.com/en/portal/dashboard> → your project →
   **User authentication settings** → set up OAuth 2.0.
2. Type of App: **Web App, Automated App or Bot** (confidential client).
3. Callback URI: the X callback URL above. Website URL:
   `https://kudicircle.qd.je`.
4. Copy the **Client ID** and **Client Secret**.
5. Note: X returns no email address on standard scopes, so X sign-ups
   get a placeholder email and can add a real one later in Settings.

## 2. Put the keys on the VM

SSH into the VM and create an environment file only you can read:

```bash
cat > ~/mercureal-chat/oauth.env <<'EOF'
OAUTH_GOOGLE_CLIENT_ID=paste-google-client-id
OAUTH_GOOGLE_CLIENT_SECRET=paste-google-client-secret
OAUTH_GITHUB_CLIENT_ID=paste-github-client-id
OAUTH_GITHUB_CLIENT_SECRET=paste-github-client-secret
OAUTH_FACEBOOK_CLIENT_ID=paste-facebook-app-id
OAUTH_FACEBOOK_CLIENT_SECRET=paste-facebook-app-secret
OAUTH_X_CLIENT_ID=paste-x-client-id
OAUTH_X_CLIENT_SECRET=paste-x-client-secret
EOF
chmod 600 ~/mercureal-chat/oauth.env
```

Only include the providers you have created so far. Then tell the
service to load it (one-time):

```bash
sudo systemctl edit mercureal-chat
```

Add:

```ini
[Service]
EnvironmentFile=/home/ubuntu/mercureal-chat/oauth.env
```

Save, then restart and check:

```bash
sudo systemctl restart mercureal-chat
curl -s https://kudicircle.qd.je/api/auth/oauth/providers
```

Configured providers show `"enabled":true`, and their buttons appear on
the sign-in screen automatically. `PUBLIC_BASE_URL` must be
`https://kudicircle.qd.je` (it already is) so callback URLs match.

## 3. Test each provider

1. Open `https://kudicircle.qd.je` in a private/incognito window.
2. Tap **Continue with Google** (or whichever you enabled), approve, and
   confirm you land signed in.
3. Sign out and sign in again with the same provider — same account, no
   duplicate.
4. With your normal account signed in, go to **Settings → Security →
   Connected accounts** and link a provider; then sign out and sign in
   with it.

## How account linking works (trust rules)

- **New user**: a KudiCircle account is created from the provider
  profile (name, photo, username from the provider handle or email).
  No password is set; the user can set one later in Connected accounts.
- **Returning user**: matched by the provider's stable user ID.
- **Existing account, same email**: auto-linked **only** when the
  provider asserts a verified email (Google, GitHub) *and* that email is
  already verified on the KudiCircle account. Otherwise the user is told
  to sign in with their password and link from Settings. This prevents
  account takeover through an unverified signup or provider email.
  Facebook and X emails are never trusted for auto-linking.
- **2FA**: accounts with authenticator 2FA still get the code prompt
  after social sign-in.
- **Unlinking**: allowed in Connected accounts, except the last
  remaining sign-in method (set a password first).

## Security notes

- Authorization-code flow with PKCE (S256) and single-use `state`
  bound to an HttpOnly cookie; Google id_tokens are signature-verified
  against Google's JWKS with issuer/audience/expiry/nonce checks.
- Secrets live only in the VM environment; the admin panel shows status
  and callback URLs, never secret values.
- Rotating a secret: generate a new one in the provider console, update
  `oauth.env`, restart the service. Existing linked accounts keep
  working.
