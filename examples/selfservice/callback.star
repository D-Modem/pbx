# Call me back. The caller keeps the calling number or keys another one,
# and the script adds a callback request for a queue. A campaign or an
# agent of the site calls the number back.
#
# For a callback that keeps the place in the queue, use the "callback"
# setting of app.queue (docs/queues.md).
#
# Route: ["callback.star", "<queue name>"]
# Source "callbacks": store with {number, queue} adds a request.

queue = args[0] if args else "support"

answer()
number = caller["id"]
if number == "" or caller["trunk"] == "":
    number = ""
if number != "":
    key = ask("We can call you back at " + digits(number) + ". To keep this number, press 1. To key another number, press 2.", max=1, wait=6)
    if key != "1":
        number = ""
if number == "":
    number = ask("Key the phone number to call, then the pound key.", max=15, wait=10)
if len(number) < 7:
    say("We did not get a phone number. Goodbye.")
    hangup()
store("callbacks", {"number": number, "queue": queue})
say("Thank you. We will call you back at " + digits(number) + ".")
hangup()
