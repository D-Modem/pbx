# Outage and service notices. The script finds the account of the
# calling number, and says the notice of its area before the menu. Then
# the call goes on to the next route.
#
# Route: ["outage.star", "<next number>"]
# Sources:
#   "accounts": the key is a phone number; the field zip.
#   "outages": the key is a ZIP code; the field notice.

next = args[0] if args else "menu"

answer()
acct = lookup("accounts", caller["id"])
if acct and acct.get("zip"):
    notice = lookup("outages", acct["zip"])
    if notice:
        say(notice["notice"])
        if ask("For more choices, press 1, or hang up.", max=1, wait=5) != "1":
            say("Goodbye.")
            hangup()
jump(exten=next)
