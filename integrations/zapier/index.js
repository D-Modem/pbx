// The Zapier app of D-PBX. The triggers are REST hooks on the control
// API (POST /api/v1/hooks), and the actions call the control API.
"use strict";

const { version } = require("./package.json");
const { version: platformVersion } = require("zapier-platform-core");
const authentication = require("./authentication");
const triggers = require("./triggers");
const creates = require("./creates");

// addToken adds the bearer token of the connection to each request.
//
//   - request: the request that Zapier sends.
//   - z, bundle: the Zapier objects; bundle.authData has the token.
function addToken(request, z, bundle) {
  request.headers = request.headers || {};
  request.headers.Authorization = `Bearer ${bundle.authData.token}`;
  return request;
}

module.exports = {
  version,
  platformVersion,
  authentication,
  beforeRequest: [addToken],
  triggers: Object.fromEntries(triggers.map((t) => [t.key, t])),
  creates: Object.fromEntries(creates.map((c) => [c.key, c])),
};
