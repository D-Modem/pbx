// secret.js makes the passwords and tokens of the demo.

// Characters of a password.
const ALPHABET = "abcdefghijklmnopqrstuvwxyz0123456789";

/**
 * secret returns a random string from the browser's secure random source.
 * The demo uses it for new passwords and provisioning tokens, so that the
 * code is safe to copy into a real server.
 *
 * @param {number} length - The number of characters.
 * @param {string} [chars] - The characters to use. The default is a-z and 0-9.
 * @returns {string} The random string.
 */
export function secret(length, chars = ALPHABET) {
  const bytes = crypto.getRandomValues(new Uint8Array(length));
  // A modulo bias of under 1 % is acceptable for a demo password.
  return Array.from(bytes, (b) => chars[b % chars.length]).join("");
}
