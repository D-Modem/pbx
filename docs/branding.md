# Branding

Each site can give the web pages and the emails of D-PBX its own look:
the name, the logo, the icon, the colors, the log-in text, the layout
of the user portal and of the call-me form, and the texts of the
emails. The web GUI, the user portal, the client portal and the
call-me form ([callme.md](callme.md)) use the look.

Each page shows the footer "Powered by D-Modem / D-PBX" with a link.
D-PBX adds the footer after the page template. No setting changes or
removes it.

## Configuration

Add a `"branding"` object to the configuration file:

    "branding": {
      "name": "Acme Phones",
      "logo": "/etc/dpbx/brand/acme.svg",
      "favicon": "/etc/dpbx/brand/acme.png",
      "colors": {"accent": "#00a86b", "background": "#0b1620", "panel": "#13222f", "text": "#eef6f2"},
      "login_text": "For Acme staff only. Ask the help desk for access.",
      "layout": "centered",
      "sites": {
        "pbx.beta.example": {"name": "Beta Clinic", "logo": "/etc/dpbx/brand/beta.png", "colors": {"accent": "#d9480f"}}
      },
      "email": {
        "voicemail": {"subject": "{{.Name}}: voicemail from {{.From}}"}
      }
    }

| Key | Description | Default |
| --- | --- | --- |
| `name` | The name in the header and in the title of each page | `D-PBX` |
| `logo` | A PNG, JPEG, GIF, WebP or SVG file of at most 512 KiB. The header shows it in place of the name. | None |
| `favicon` | A PNG, ICO or SVG file of the browser icon | None |
| `colors.accent` | Links, buttons and the line under the header | The theme |
| `colors.background` | The page | The theme |
| `colors.panel` | The header, the tables and the forms | The theme |
| `colors.text` | The text | The theme |
| `login_text` | Text above the log-in forms, for example a notice | None |
| `layout` | The layout of the user portal and of the call-me form: `default`, `centered` or `wide` | `default` |
| `sites` | A look for each host name of the web GUI. Each key is a host name, for example the domain of a site or of a tenant. A field that the site does not set comes from the main look. | None |
| `email` | The texts of the emails. See [Email templates](#email-templates). | None |

A color is `#rgb` or `#rrggbb`. D-PBX refuses other values, so that a
color cannot change other parts of the style.

D-PBX selects the site by the host name in the address of the page,
with no port. Behind a reverse proxy, send the host name of the
browser to D-PBX (the `Host` header).

## Layouts

| Layout | User portal | Call-me form |
| --- | --- | --- |
| `default` | The standard width | The form at the left |
| `centered` | A narrow column in the middle | The form in the middle |
| `wide` | The full width of the window | A wider form |

## Email templates

A template changes the subject or the text of one kind of email. A
template is a Go text template. `{{.Subject}}` and `{{.Text}}` are the
standard texts, and `{{.Name}}` is the name of the main look.

| Kind | Fields |
| --- | --- |
| `voicemail` | `From`, `Box`, `Time`, `Length`, `Transcript` |
| `fax` | `From`, `To`, `Pages`, `Time`, `Station` |
| `report` | `Day` (the queue report) |
| `alarm` | `Alarm`, `Severity`, `Source`, `Object` |

For example, a voicemail email with the text of the site before the
standard text:

    "email": {
      "voicemail": {
        "subject": "{{.Name}}: new message in box {{.Box}}",
        "text": "Hello,\n\n{{.Text}}\nThe {{.Name}} team"
      }
    }

A template with an error at run time sends the standard text. An empty
`subject` or `text` keeps the standard text.
