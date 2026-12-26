// The connection of the app: the address of the control API and a
// token. The test reads the health checks.
"use strict";

module.exports = {
  type: "custom",
  fields: [
    { key: "base_url", label: "API address", required: true, type: "string",
      helpText: "The address of the D-PBX control API, for example `https://pbx.example.com:8090`. Zapier must reach it over the internet: use a reverse proxy with HTTPS." },
    { key: "token", label: "Token", required: true, type: "password",
      helpText: "A token of the control API. Make one with `dpbx -new-token` and put its hash in the `api` object." },
  ],
  test: { url: "{{bundle.authData.base_url}}/api/v1/health" },
  connectionLabel: "{{bundle.authData.base_url}}",
};
