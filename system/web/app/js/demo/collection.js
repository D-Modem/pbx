// collection.js keeps the rows of one table of the demo database.
import { ApiError } from "../api/backend.js";

// Collection is a table with numeric IDs. A subclass changes view() to
// hide secrets, or check() to refuse bad rows.
export class Collection {
  // constructor wraps the stored rows.
  //   - rows: the array of rows in the saved state. The collection
  //     changes this array, so that a save writes the changes.
  //   - noun: the name of a row in the error texts, for example "trunk".
  constructor(rows, noun) {
    this.rows = rows;
    this.noun = noun;
  }

  // view returns the row as the API gives it. The default is a copy.
  view(row) {
    return structuredClone(row);
  }

  // check throws an ApiError if a row is not valid. The default accepts
  // all rows.
  //   - row: the new row.
  //   - old: the row before the change; undefined for a new row.
  check(row, old) {}

  // merge returns the row after an update. The default replaces each
  // field that the body has.
  //   - old: the stored row.
  //   - body: the fields of the request.
  merge(old, body) {
    return { ...old, ...body, id: old.id };
  }

  list() {
    return this.rows.map((r) => this.view(r));
  }

  // find returns the stored row, or throws a 404 ApiError.
  //   - id: the ID, as a number or as text.
  find(id) {
    const row = this.rows.find((r) => r.id === Number(id));
    if (!row) throw new ApiError(404, `No such ${this.noun}.`);
    return row;
  }

  get(id) {
    return this.view(this.find(id));
  }

  add(body) {
    const row = { ...body, id: Math.max(0, ...this.rows.map((r) => r.id)) + 1 };
    this.check(row);
    this.rows.push(row);
    return this.view(row);
  }

  update(id, body) {
    const old = this.find(id);
    const row = this.merge(old, body);
    this.check(row, old);
    Object.assign(old, row);
    return this.view(old);
  }

  remove(id) {
    const row = this.find(id);
    this.rows.splice(this.rows.indexOf(row), 1);
    return null;
  }
}

// SecretCollection is a table with password fields. The API never gives
// a secret. It gives only if the row has one (for example has_sip_secret),
// and an empty secret in an update keeps the old secret.
export class SecretCollection extends Collection {
  // constructor names the secret fields.
  //   - rows, noun: as for Collection.
  //   - secrets: the names of the secret fields.
  constructor(rows, noun, secrets) {
    super(rows, noun);
    this.secrets = secrets;
  }

  view(row) {
    const out = super.view(row);
    for (const s of this.secrets) {
      out["has_" + s] = Boolean(out[s]);
      delete out[s];
    }
    return out;
  }

  merge(old, body) {
    const row = super.merge(old, body);
    for (const s of this.secrets) if (!body[s]) row[s] = old[s];
    return row;
  }
}
