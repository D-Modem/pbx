-- Log in with an extension and a PIN (or a time-based PIN), then go to
-- the "local" context as that user. After 3 wrong entries the call
-- ends.
-- Route: ["login.lua"]

answer()
for attempt = 1, 3 do
  local user = ask("Key your extension, then pound.", 6, 10)
  local entry = ask("Key your PIN, then pound.", 14, 10)
  if user ~= "" and check_pin(user, entry) then
    log("login " .. user .. " from " .. caller.id)
    say("Thank you.")
    jump("local", caller.dialled, "", user)
  end
  say("That is not correct.")
end
hangup(21) -- call rejected
