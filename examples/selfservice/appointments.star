# Appointments: hear, cancel or book an appointment by the calling number.
#
# Route: ["appointments.star", "<operator number>"]
# Sources:
#   "appointments": the key is a phone number; the fields are id, at and
#     with_whom; store with {id, status} changes the status.
#   "slots": the key is 1, 2 or 3; the fields are id and label of a
#     free slot.
#   "bookings": store with {slot, phone} books a slot.

operator = args[0] if args else "0"

def book():
    """Says up to three free slots and books the one that the caller
    picks. Tells if a slot was booked."""
    free = []
    for n in ["1", "2", "3"]:
        slot = lookup("slots", n)
        if slot:
            free.append(slot)
    if not free:
        say("There are no free appointments. Please call again later.")
        return False
    text = ""
    for i, slot in enumerate(free):
        text += "For " + slot["label"] + ", press " + str(i + 1) + ". "
    key = ask(text, max=1, wait=8)
    if key in [str(i + 1) for i in range(len(free))]:
        slot = free[int(key) - 1]
        store("bookings", {"slot": slot["id"], "phone": caller["id"]})
        say("Your appointment is booked for " + slot["label"] + ".")
        return True
    return False

answer()
appt = lookup("appointments", caller["id"])
if appt:
    say("Your next appointment is on " + appt["at"] + " with " + appt["with_whom"] + ".")
    key = ask("To cancel it, press 1. To book another appointment, press 2. For an agent, press 0.", max=1, wait=6)
    if key == "1":
        store("appointments", {"id": appt["id"], "status": "cancelled"})
        say("Your appointment is cancelled.")
    elif key == "2":
        book()
    elif key == "0":
        jump(exten=operator)
else:
    key = ask("You have no appointment. To book one, press 1. For an agent, press 0.", max=1, wait=6)
    if key == "1":
        book()
    elif key == "0":
        jump(exten=operator)
say("Goodbye.")
hangup()
