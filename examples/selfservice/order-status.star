# Order or ticket status. The caller keys the number of the order (or of
# the ticket) and hears its status.
#
# Route: ["order-status.star", "<source>", "<operator number>"]
#   The source is "orders" by default; use "tickets" for a helpdesk.
# Source: the key is the number; the fields are status and eta.

source = args[0] if len(args) > 0 else "orders"
operator = args[1] if len(args) > 1 else "0"

answer()
for _ in range(3):
    number = ask("Key your " + source[:-1] + " number, then the pound key. For an agent, press 0.", max=12, wait=10)
    if number == "0":
        jump(exten=operator)
    if number == "":
        continue
    rec = lookup(source, number)
    if rec == None:
        say("We did not find " + digits(number) + ".")
        continue
    text = "The status of " + digits(number) + " is " + rec["status"] + "."
    if rec.get("eta"):
        text += " The expected date is " + rec["eta"] + "."
    say(text)
    key = ask("For another number, press 1. For an agent, press 0.", max=1, wait=5)
    if key == "0":
        jump(exten=operator)
    if key != "1":
        break
say("Goodbye.")
hangup()
