# Fleet mode behind an authenticating reverse proxy

Run the console on alpha and enroll alpha, beta, and gamma over an owner-controlled private network such as WireGuard. This example uses nginx on alpha to terminate HTTPS and authenticate the owner's browser. Tailscale is not required. Every daemon connects outbound to `https://console.example.com` with its own scoped credential.

The console and proxy run on the same machine. Firewall port 443 to the owner's devices and fleet machines; do not publish this example on the public internet. Install tmux and signed-in agent CLIs on each worker as in the [fleet prerequisites](./fleet-tailscale.md#before-you-start). Use a certificate trusted by every browser and daemon, never disable certificate verification.

## Set up alpha

Configure the console with an explicit identity header, trusted source IP, and HTTPS address:

```bash
atc-tower setup console --access proxy-header \
  --base-url https://console.example.com \
  --owner-login owner@example.com \
  --proxy-identity-header X-Authenticated-User \
  --proxy-trusted-addresses 127.0.0.1 \
  --machine alpha
```

Save the owner token in your password manager. Setup stores its digest and proxy settings in the service env file. It prints a one-use join string for alpha. The backend remains `127.0.0.1:8741`; never bind it to a network interface. No database server is required.

## Configure nginx on alpha

Create an nginx password file outside the repository using your normal credential-management tool, with the user name `owner@example.com`. Keep its password independent of the console's owner token. Install the TLS certificate and key with appropriate permissions. The paths below name files you supply.

Place these maps in nginx's `http` context:

```nginx
map $http_upgrade $atc_connection {
    default upgrade;
    '' close;
}

# Daemons use Bearer credentials; registration uses a one-use join credential.
# Bypassing basic auth supplies no browser identity and grants no owner access.
map $http_authorization $atc_authorization {
    default "";
    "~^Bearer " $http_authorization;
}

map $http_authorization $atc_browser_realm {
    default "CodeATC";
    "~^Bearer " off;
}

map $uri $atc_realm {
    default $atc_browser_realm;
    /v1/machines/register off;
}
```

Use this server in the same context, with a private-network DNS record for `console.example.com` pointing at alpha:

```nginx
server {
    listen 443 ssl;
    server_name console.example.com;
    ssl_certificate /etc/nginx/tls/console.crt;
    ssl_certificate_key /etc/nginx/tls/console.key;

    auth_basic $atc_realm;
    auth_basic_user_file /etc/nginx/codeatc.htpasswd;

    location / {
        proxy_pass http://127.0.0.1:8741;
        proxy_bind 127.0.0.1;
        proxy_http_version 1.1;
        proxy_set_header Host console.example.com;
        proxy_set_header Authorization $atc_authorization;
        proxy_set_header X-Forwarded-Proto https;
        # Replace all client copies, never append to them.
        proxy_set_header X-Authenticated-User $remote_user;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection $atc_connection;
        proxy_buffering off;
        proxy_read_timeout 3600s;
        client_max_body_size 16m;
    }
}
```

Validate with `nginx -t` and reload through your service manager. nginx authenticates browsers before setting their identity. A request with a Bearer header skips basic auth but has no `$remote_user`, so the console refuses every browser route. Registration and daemon routes validate their own credentials. Forward `Authorization` unchanged for daemons. Keep WebSocket upgrades and unbuffered event streams enabled.

With oauth2-proxy or another identity service, replace nginx basic auth with that service's authentication integration. The same rules apply: discard all client identity headers, set one verified identity, and pass daemon credentials without an interactive redirect. Do not put a JWT assertion in an identity header: this provider compares a login; it does not verify JWTs.

## Sign in and enroll the fleet

Open `https://console.example.com`, authenticate to nginx, then sign in with the console owner token. The proxy identity alone grants no owner session. Make one-use join strings for beta and gamma on the Machines page. On each named machine, run `atcd setup <join-string>` using its own string; run alpha's setup command from the console output too. Keep the strings private and out of shell history. No worker needs the proxy password or the owner token.

## Verify the deployment

Run the [fleet release checks](../plan.md#fleet-mode) on these three machines over the private network. In addition, verify:

- The console listens only on loopback, and nginx binds its upstream source to the configured IP.
- A direct request from an unlisted loopback IP with a forged owner identity gets `403`; forwarding headers do not change it.
- A browser identity that differs from the owner, duplicate identity values, and a Bearer-only request to an owner route are refused.
- Sign-in still requires the owner token; cross-origin mutations and WebSocket upgrades are refused even with a valid session.
- Daemon registration, watch streams, messages, terminal relays, and reconnects work without basic-auth credentials or Tailscale.

The automated provider and handler tests use synthetic requests and cover the trust boundary without a live proxy or external identity service. The multi-machine and phone release checks require an operator's real fleet; passing unit tests does not certify those checks.
