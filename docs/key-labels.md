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

The D-Modem D-PBX mark is on the ruler line and next to the name above
each strip. These marks are outside the outlines, so they are cut away.

If a strip is longer than the page, D-PBX turns it 90 degrees. If a
strip is larger than the page in the two directions, select larger
paper.

Long labels get a smaller font, down to 4 points. A label that does not
fit at 4 points ends with "...". The first line of each label is bold.

> **Caution:** No template is tested on a real phone yet. Some sizes
> come from published label templates, and the others are estimates
> ([Built-in templates](#built-in-templates)). Print one sheet on plain
> paper and compare the strips with the phone before you print more. If
> a size is not correct, make a template with the correct size
> ([Templates](#templates)) and tell us the correct size.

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

## Number cards

Single-line phones (for example 2500-style desk phones, wall phones
and hotel phones) have a paper card with the telephone number. The
`number-card-2500`, `number-card-wall` and `hotel-faceplate` templates
make these cards. Type the lines of the card on one line, with `|`
between them, for example `555-0100|Room 214`. The hotel faceplate has
one line for each service, for example `Front desk|0`, and a brand band
for the logo of the hotel.

The windows of these phones are not all the same size. Measure the
window, and make a template if the size is different.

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

The "Sizes" column tells where the sizes of a template come from:

- **Published template**: measured from a label template of the
  vendor, or from a template that a dealer made to fit the phone. The
  `source` of the template names the document.
- **Estimate**: no published size was found. The size comes from the
  usual key spacing and from photos.

| Template | Phones | Keys | Sizes |
| --- | --- | --- | --- |
| `att-definity-7406d` | AT&T / Lucent Definity 7406D, 7406D+ | 6 | Estimate |
| `att-definity-8410d` | AT&T / Lucent Definity 8410D, 8410B | 10 | Estimate |
| `att-definity-8434dx` | AT&T / Lucent Definity 8434D, 8434DX, 7434D | 34 | Estimate |
| `att-partner-18d` | AT&T / Lucent Partner 18D, Partner MLS-18D | 12 | Estimate |
| `att-partner-34d` | AT&T / Lucent Partner 34D, Partner MLS-34D | 24 | Estimate |
| `aastra-6731i` | Aastra / Mitel 6730i, 6731i | 8 | Published template |
| `aastra-6753i` | Aastra / Mitel 6751i, 6753i | 6 | Published template |
| `aastra-6755i` | Aastra / Mitel 6755i | 6 | Published template |
| `aastra-m670i` | Aastra / Mitel M670i | 36 | Published template |
| `mitel-6865i` | Aastra / Mitel Mitel 6865i | 8 | Estimate |
| `alcatel-4028` | Alcatel-Lucent IP Touch 4028, IP Touch 4029, 8028 Premium, 8029 Premium | 10 | Estimate |
| `avaya-1608` | Avaya 1608, 1608-I | 8 | Estimate |
| `avaya-1616` | Avaya 1616, 1616-I | 16 | Estimate |
| `avaya-4406` | Avaya 4406D+, 4606 | 6 | Published template |
| `avaya-4412` | Avaya 4412D+, 4424D+, 4624 | 12 | Published template |
| `avaya-4450` | Avaya 4450 DSS unit | 14 | Published template |
| `avaya-4612` | Avaya 4612 | 6 | Published template |
| `avaya-6408` | Avaya 6408D, 6408D+ | 8 | Published template |
| `avaya-6416` | Avaya 6416D+M | 17 | Published template |
| `avaya-6424` | Avaya 6424D+M | 24 | Published template |
| `avaya-bm32` | Avaya BM32 | 32 | Estimate |
| `avaya-sbm24` | Avaya SBM24 | 24 | Estimate |
| `avaya-xm24` | Avaya XM24 expansion module | 24 | Published template |
| `cisco-6941` | Cisco 6941, 6945 | 4 | Estimate |
| `cisco-6961` | Cisco 6961 | 12 | Estimate |
| `cisco-7861` | Cisco 7861 | 16 | Estimate |
| `cisco-spa500s` | Cisco SPA500S | 32 | Published template |
| `cisco-spa501g` | Cisco SPA501G | 8 | Estimate |
| `cisco-spa509g` | Cisco SPA509G | 12 | Estimate |
| `intertel-8520` | Inter-Tel Axxess 8520, Eclipse 8520 | 11 | Estimate |
| `intertel-8560` | Inter-Tel Axxess 8560, Axxess 8660, Eclipse 8560 | 16 | Estimate |
| `mitel-5212` | Mitel 5212, 5312 | 12 | Estimate |
| `mitel-5224` | Mitel 5224, 5324 | 24 | Estimate |
| `mitel-superset-4dn` | Mitel SUPERSET 4, SUPERSET 4DN | 15 | Estimate |
| `nec-dterm-16` | NEC Dterm DTH-16D, DTR-16D, DTL-12D | 16 | Estimate |
| `nec-dterm-32` | NEC Dterm DTH-32D, DTR-32D | 32 | Estimate |
| `nec-dterm-8` | NEC Dterm DTH-8D, DTR-8D | 8 | Estimate |
| `nortel-m2006` | Nortel Meridian M2006 | 6 | Estimate |
| `nortel-m2008` | Nortel Meridian M2008, M2008HF | 8 | Estimate |
| `nortel-m2616` | Nortel Meridian M2616 | 16 | Estimate |
| `nortel-m2616-kbm` | Nortel Meridian M2616 key-based module (22 keys) | 22 | Estimate |
| `nortel-m7310` | Nortel Norstar M7310, Norstar T7316 | 12 | Estimate |
| `nortel-m7324` | Nortel Norstar M7324 | 24 | Estimate |
| `nortel-t7316e` | Nortel Norstar T7316E, BCM T7316E | 16 | Estimate |
| `panasonic-12key` | Panasonic KX-DT343, KX-NT343, KX-T7730 | 12 | Estimate |
| `panasonic-24key` | Panasonic KX-DT346, KX-NT346, KX-HDV230, KX-UT136 | 24 | Estimate |
| `panasonic-ut133` | Panasonic KX-UT133 | 12 | Estimate |
| `polycom-ip-em` | Poly SoundPoint IP Expansion Module | 14 | Estimate |
| `polycom-vvx-em-paper` | Poly VVX Paper Expansion Module | 40 | Estimate |
| `hotel-faceplate` | Single-line phones Hotel phone faceplate card (Teledex, Cetis, Bittel and others) | 6 | Estimate |
| `number-card-2500` | Single-line phones 2500-style desk phone number card (Western Electric, ITT, Cortelco) | 1 | Estimate |
| `number-card-wall` | Single-line phones Wall phone number card (2554-style) | 1 | Estimate |
| `snom-300` | Snom 300 | 6 | Estimate |
| `snom-320` | Snom 320, 360, 370 | 12 | Estimate |
| `snom-d7` | Snom D7 | 18 | Estimate |
| `toshiba-dkt-10` | Toshiba DKT2010-SD, DKT3010-SD, DKT3010-S | 10 | Estimate |
| `toshiba-dkt-20` | Toshiba DKT2020-SD, DKT3020-SD | 20 | Estimate |
| `siemens-optipoint500` | Unify (Siemens) optiPoint 410 standard, optiPoint 410 advance, optiPoint 420 standard, optiPoint 420 advance, optiPoint 500 standard, optiPoint 500 advance | 12 | Published template |
| `siemens-optiset-e-basic` | Unify (Siemens) optiset E basic | 8 | Published template |
| `siemens-optiset-e-standard` | Unify (Siemens) optiset E standard, optiset E advance, optiset E memory | 8 | Published template |
| `unify-keymodule15` | Unify (Siemens) OpenStage Key Module 15 | 18 | Published template |
| `unify-openstage15` | Unify (Siemens) OpenStage 15, OpenStage 30 T | 8 | Published template |
| `we-1a2-10button` | Western Electric / Bell System 1A2 10-button key set (2830) | 10 | Estimate |
| `we-1a2-6button` | Western Electric / Bell System 1A2 6-button key set (565HK, 2565HK) | 6 | Estimate |
| `we-call-director-18` | Western Electric / Bell System Call Director 18-button | 18 | Estimate |
| `we-call-director-30` | Western Electric / Bell System Call Director 30-button | 30 | Estimate |
| `we-comkey-1434` | Western Electric / Bell System COM KEY 416, 718, 1434 sets | 20 | Estimate |
| `yealink-exp38` | Yealink EXP38 | 38 | Estimate |
| `yealink-t2x` | Yealink T26P, T28P, T38G | 10 | Estimate |

The published sizes come from these documents:

- Avaya IP Office DSS key label templates (`dss_key_label_template.zip`,
  Word, 2005): the 4400, 4600 and 6400 sets, the 4450 and the XM24.
- Aastra 6700i family designation labels, document eud-0981 version
  1.3 (2009): the 6730i, 6731i, 6751i, 6753i, 6755i and M670i.
- The SPA500S sidecar template of paperstreetonline.com (2015), at its
  own print scale of 90 %.
- The key label templates of tkns.de (Word): the OpenStage 15, the
  OpenStage Key Module 15, the optiPoint 410, 420 and 500, and the
  optiset E.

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
| `status` | `tested` (checked on a real phone), `published` (from a published label template) or `untested` (an estimate) |
| `source` | The document that the sizes come from |
| `note` | A note for the sysop, for example how to put in the strips |
| `defaults` | Strip values that each strip gets if it does not set them |
| `strips` | The strips (refer to the next table) |

Each strip has a grid of cells: `columns` cells across and `rows` cells
down, inside the margins and under the brand band. A `gap` puts space
between the rows. All sizes are in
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
| `gap` | `0` | The space between two rows of cells, for a strip with space between its labels |
| `align` | `left` | `left`, `center` or `right` |
| `lines` | `2` | The most lines of text in a cell |
| `font` | `8` (`base`: `7`) | The largest font size, in points |
| `dividers` | `lines` | `lines` for a line between the cells, or `none` |
| `bold_first` | `false` (`base`: `true`) | Writes the first line of each label in bold |

To measure a phone, measure the clear cover: the width and the height
of the area under it, and the distance from the top of the area to the
first key. Make the margins so that each cell is next to its key.
