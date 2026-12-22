# After-hours line. It says a message and sends callers who press 0 to
# the operator route. Route: ["after-hours.star", "<operator number>"]

operator = args[0] if args else "0"

answer()
for attempt in range(3):
    key = ask("Our office is closed. Press 0 for the operator, or hang up.", max=1, wait=5)
    if key == "0":
        jump(exten=operator)
    if key != "":
        say("That is not a choice.")
say("Goodbye.")
hangup()
