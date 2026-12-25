# Key labels

Many desk phones and key modules have paper labels under a clear cover
next to their keys. D-PBX makes a PDF of these labels. You print the
PDF, cut the strips and put them in the phone.

You can make the PDF in three places:

- The **Key labels** page of the web GUI. The page of a device has a
  link that fills in the labels from the lines of the device.
- The browser version at <https://d-modem.github.io/pbx/labels/>. It
  needs no D-PBX server. The labels and the logo stay in the browser.
- The command `dpbx-labels`.

The three use the same code (`service/keylabels`) and the same
templates. D-PBX writes the PDF itself. It does not need LaTeX or other
programs.

## Print the labels

1. Select the phone.
2. Type the labels: one key on each line, from key 1. Put `|` between
   the lines of one label, for example `Reception|200`. An empty line
   is a key with no label.
3. Select the paper. You can also type a custom size: `WxH` in
   millimetres (for example `100x150`) or `WxHin` in inches (for
   example `4x6in`).
4. Optional: set the company name, the brand colour and the logo
   ([Company brand](#company-brand)).
5. Make the PDF and print it at actual size (100 %). Do not use "fit to
   page".
6. Measure the line at the bottom of the page. It must be 100 mm. If it
   is not 100 mm, the printer changed the scale: correct the print
   settings and print again.
7. Cut each strip on its outline and put it under the cover.

If a strip is longer than the page, D-PBX turns it 90 degrees. If a
strip is larger than the page in the two directions, select larger
paper.

Long labels get a smaller font, down to 4 points. A label that does not
fit at 4 points ends with "...". The first line of each label is bold.

> **Caution:** No template is tested on a real phone yet. The sizes come
> from photos and from the label templates of the vendors. Print one
> sheet on plain paper and compare the strips with the phone before you
> print more. If a size is not correct, make a template with the correct
> size ([Templates](#templates)) and tell us the correct size.

## Labels from a device

The device page has the link **Print the key labels of this device**.
The Key labels page then gets these labels:

- Key N gets the name and the number of the extension on line N.
- The device setting `label.N` replaces the label of key N. Use it for
  keys that are not lines, for example busy lamp or speed dial keys.
  Put it in **Other settings**: `label.13=Reception|200`.

If a template has the provisioning profile of the device in
`profiles`, the page selects that template. For example, the Poly VVX
paper expansion module has the profile `polycom-vvx`.

## Company brand

Some strips have a brand band at the top (`header` in the template).
The band shows the logo at the left and the company name in the brand
colour. A strip with no band has no brand, because the phone has no
clear area for it. The page footer always shows the company name.

The logo can be a PNG, JPEG or GIF file. A transparent part of the logo
becomes white.

The web GUI can have a default brand. Add `"key_labels"` to the
`"web"` object:

    "web": {
      "key_labels": {
        "templates": "/etc/dpbx/label-templates",
        "brand": "Acme Telephone",
        "color": "#c81e3c",
        "logo": "/etc/dpbx/logo.png"
      }
    }

| Key | Default | Description |
| --- | --- | --- |
| `templates` | none | A folder of more templates (`*.json`). A template there replaces a built-in template with the same name. |
| `brand` | none | The default company name |
| `color` | `#000000` | The default brand colour |
| `logo` | none | A PNG, JPEG or GIF file: the default logo. The form can replace it or turn it off. |

## The dpbx-labels command

    dpbx-labels -list
    dpbx-labels -phone snom-320 -keys keys.txt -paper a4 -o labels.pdf

| Option | Description |
| --- | --- |
| `-list` | Shows the templates and the paper sizes |
| `-phone NAME` | The template |
| `-keys FILE` | The labels file, in the format of the form. `-` reads standard input. |
| `-paper NAME` | A paper name, or `WxH` in mm, or `WxHin` in inches. Default `letter`. |
| `-landscape` | Turns the paper |
| `-copies N` | The number of sets of strips. Default 1. |
| `-brand`, `-brand-color`, `-brand-logo` | The company brand |
| `-templates DIR` | A folder of more templates |
| `-o FILE` | The PDF file. `-` writes standard output. |

## Paper sizes

`letter`, `a4`, `legal`, `tabloid`, `ledger` (tabloid in landscape),
`executive`, `half-letter`, `a3`, `a5`, `a6`, `b4` and `b5`, in portrait
or landscape. A custom size can be 50 to 1200 mm on each side.

## Built-in templates

| Template | Phones | Keys |
| --- | --- | --- |
| `aastra-6731i` | Aastra / Mitel 6731i, 6730i | 8 |
| `aastra-6753i` | Aastra / Mitel 6753i | 6 |
| `aastra-m670i` | Aastra / Mitel M670i | 36 |
| `avaya-1608` | Avaya 1608, 1608-I | 8 |
| `avaya-1616` | Avaya 1616, 1616-I | 16 |
| `avaya-6416` | Avaya 6416D+M | 16 |
| `avaya-6424` | Avaya 6424D+M | 24 |
| `avaya-bm32` | Avaya BM32 | 32 |
| `avaya-sbm24` | Avaya SBM24 | 24 |
| `cisco-6941` | Cisco 6941, 6945 | 4 |
| `cisco-6961` | Cisco 6961 | 12 |
| `cisco-7861` | Cisco 7861 | 16 |
| `cisco-spa500s` | Cisco SPA500S | 32 |
| `cisco-spa501g` | Cisco SPA501G | 8 |
| `cisco-spa509g` | Cisco SPA509G | 12 |
| `panasonic-12key` | Panasonic KX-DT343, KX-NT343, KX-T7730 | 12 |
| `panasonic-24key` | Panasonic KX-DT346, KX-NT346, KX-HDV230, KX-UT136 | 24 |
| `polycom-ip-em` | Poly SoundPoint IP Expansion Module | 14 |
| `polycom-vvx-em-paper` | Poly VVX Paper Expansion Module | 40 |
| `siemens-optipoint410` | Unify (Siemens) optiPoint 410, 420 | 12 |
| `snom-300` | Snom 300 | 6 |
| `snom-320` | Snom 320, 360, 370 | 12 |
| `snom-d7` | Snom D7 | 18 |
| `unify-keymodule15` | Unify OpenStage Key Module 15 | 12 |
| `unify-openstage15` | Unify OpenStage 15 | 8 |
| `yealink-exp38` | Yealink EXP38 | 38 |
| `yealink-t2x` | Yealink T26P, T28P, T38G | 10 |

Phones that show their key labels on a screen (for example the Yealink
T4x and the Poly VVX phones) have no paper labels. They have no
template.

## Templates

A template is a JSON file. Its name is the file name with no `.json`.
A template can extend a parent template with `"extends"`. It then gets
the values of the parent and replaces only the values that it sets. A
family template has `"abstract": true`; it is not in the list. The
built-in families are `base` (the default fonts and margins) and one
family for each vendor, for example `cisco`.

    {
      "extends": "cisco",
      "models": ["SPA509G"],
      "defaults": {"header": 10},
      "strips": [
        {"name": "Left keys", "width": 22, "height": 56, "rows": 6},
        {"name": "Right keys", "width": 22, "height": 56, "rows": 6, "first": 7}
      ]
    }

| Key | Description |
| --- | --- |
| `extends` | The parent template |
| `abstract` | `true` for a family template |
| `vendor`, `models` | The vendor and the model names |
| `profiles` | The provisioning profiles of the phone, for the device page |
| `status` | `tested` or `untested` |
| `note` | A note for the sysop, for example how to put in the strips |
| `defaults` | Strip values that each strip gets if it does not set them |
| `strips` | The strips (refer to the next table) |

Each strip has a grid of cells: `columns` cells across and `rows` cells
down, inside the margins and under the brand band. All sizes are in
millimetres.

| Key | Default | Description |
| --- | --- | --- |
| `name` | none | The name, for example `Left keys` |
| `width`, `height` | none | The size of the strip |
| `rows` | none | The number of cells down |
| `columns` | `1` | The number of cells across |
| `first` | `1` | The key number of the first cell. Key numbers count over all strips of the phone. |
| `order` | `down` | `down`: down each column, then the next column. `across`: across each row, then the next row. |
| `margin` | `[0, 0, 0, 0]` (`base`: `[1, 0.5, 1, 0.5]`) | The margins of the grid: top, right, bottom, left |
| `header` | `0` | The height of the brand band at the top. `0` for no band. |
| `align` | `left` | `left`, `center` or `right` |
| `lines` | `2` | The most lines of text in a cell |
| `font` | `8` (`base`: `7`) | The largest font size, in points |
| `dividers` | `lines` | `lines` for a line between the cells, or `none` |
| `bold_first` | `false` (`base`: `true`) | Writes the first line of each label in bold |

To measure a phone, measure the clear cover: the width and the height
of the area under it, and the distance from the top of the area to the
first key. Make the margins so that each cell is next to its key.
