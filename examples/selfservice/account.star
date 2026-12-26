# Account self-service: the balance and the last payment.
#
# The script finds the account of the calling number with no keys. The
# caller can pick another account: the caller keys the phone number of
# that account, then its PIN. Five wrong PINs lock that account for 15
# minutes. Then the menu goes on with the other account.
#
# Route: ["account.star", "<operator number>"]
# Source "accounts": the key is a phone number; the fields are name,
# account, balance, last_payment, last_payment_date and pin.

operator = args[0] if args else "0"

def other_account():
    """Asks for the phone number and the PIN of another account, three
    times at most. Gives the record, or None."""
    for _ in range(3):
        number = ask("Key the phone number of the account, then the pound key.", max=15, wait=10)
        if number == "":
            continue
        pin = ask("Key the PIN of the account, then the pound key.", max=8, wait=10)
        if verify("accounts", number, pin):
            return lookup("accounts", number)
        say("The phone number or the PIN is not correct.")
    return None

answer()
rec = lookup("accounts", caller["id"])
if rec:
    say("Hello " + rec["name"] + ".")
else:
    say("We did not find an account for this phone number.")

quiet = 0
for _ in range(20):
    if rec:
        key = ask("For the balance, press 1. For the last payment, press 2. For another account, press 3. For an agent, press 0.", max=1, wait=6)
    else:
        key = ask("For another account, press 3. For an agent, press 0.", max=1, wait=6)
    if key == "":
        quiet += 1
        if quiet == 2:
            break
        continue
    quiet = 0
    if key == "0":
        jump(exten=operator)
    elif key == "1" and rec:
        say("The balance of account " + digits(rec["account"]) + " is " + rec["balance"] + " dollars.")
    elif key == "2" and rec:
        say("The last payment was " + rec["last_payment"] + " dollars on " + rec["last_payment_date"] + ".")
    elif key == "3":
        found = other_account()
        if found == None:
            break
        rec = found
        say("Account " + digits(rec["account"]) + ", " + rec["name"] + ".")
    else:
        say("That is not a choice.")
say("Thank you for your call. Goodbye.")
hangup()
