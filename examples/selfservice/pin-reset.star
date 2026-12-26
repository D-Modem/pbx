# PIN reset with a one-time code. The caller keys the account number,
# then the six digit code of the authenticator app, then a new PIN two
# times. Five wrong codes lock the account for 15 minutes.
#
# Route: ["pin-reset.star", "<operator number>"]
# Source "account_numbers": the key is an account number; the field is
# totp (the base32 secret of the authenticator), and no pin. store with
# {account, pin} sets the PIN.

operator = args[0] if args else "0"

answer()
done = False
for _ in range(3):
    account = ask("Key your account number, then the pound key.", max=12, wait=10)
    if account == "":
        continue
    code = ask("Key the six digit code of your authenticator app.", max=6, wait=15)
    # The source gives only "totp", so verify checks only the code.
    if not verify("account_numbers", account, code):
        say("The account or the code is not correct.")
        continue
    new = ask("Key a new PIN of four to eight digits, then the pound key.", max=8, wait=10)
    again = ask("Key the new PIN again, then the pound key.", max=8, wait=10)
    if len(new) < 4 or new != again:
        say("The two PINs are not the same, or are too short.")
        continue
    store("account_numbers", {"account": account, "pin": new})
    say("Your new PIN is set.")
    done = True
    break
if not done and ask("For an agent, press 0.", max=1, wait=5) == "0":
    jump(exten=operator)
say("Goodbye.")
hangup()
