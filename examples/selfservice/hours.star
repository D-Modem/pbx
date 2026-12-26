# Hours and locations. The caller keys a ZIP code and hears the nearest
# location, its address and its hours.
#
# Route: ["hours.star"]
# Source "locations": the key is a ZIP code; the fields are name,
# address and hours.

answer()
for _ in range(3):
    zipcode = ask("Key your five digit ZIP code.", max=5, wait=10)
    if zipcode == "":
        continue
    loc = lookup("locations", zipcode)
    if loc == None:
        say("We have no location near " + digits(zipcode) + ".")
        continue
    say(loc["name"] + " is at " + loc["address"] + ". The hours are " + loc["hours"] + ".")
    if ask("To hear it again, press 1.", max=1, wait=4) != "1":
        break
    say(loc["name"] + " is at " + loc["address"] + ". The hours are " + loc["hours"] + ".")
    break
say("Goodbye.")
hangup()
