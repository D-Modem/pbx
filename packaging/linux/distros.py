#!/usr/bin/env python3
"""distros.py - print the container images that test the deb, rpm and
Arch Linux packages, as a JSON list.

The list has one image for each release of each distribution that is
not at end of life, from the API of https://endoflife.date, and the
rolling distributions. The Alpine branches come from the same rule
(.github/workflows/packages.yml).

Usage: distros.py
"""
import json
import urllib.request

# The distributions: the endoflife.date product and the image of a
# release. "{}" is the release name, for example "12" or "24.04".
PRODUCTS = {
    "debian": "debian:{}-slim",
    "ubuntu": "ubuntu:{}",
    "fedora": "fedora:{}",
    "almalinux": "almalinux:{}",
    "rocky-linux": "rockylinux/rockylinux:{}",
    "opensuse": "opensuse/leap:{}",
}

# The rolling distributions have no releases.
ROLLING = ["archlinux:latest", "opensuse/tumbleweed:latest"]


def releases(product):
    """Return the names of the releases of a product that are not at end
    of life, newest first.

    product: the endoflife.date product, for example "debian".
    """
    url = f"https://endoflife.date/api/v1/products/{product}/"
    with urllib.request.urlopen(url, timeout=30) as r:
        data = json.load(r)["result"]
    return [rel["name"] for rel in data["releases"] if not rel["isEol"]]


def main():
    images = [tpl.format(name) for product, tpl in PRODUCTS.items() for name in releases(product)]
    print(json.dumps(images + ROLLING))


if __name__ == "__main__":
    main()
