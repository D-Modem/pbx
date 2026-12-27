# Contributing

We accept contributions: issues, fixes and new features. Before you send
a change, run `go vet ./... && go test -race ./...`. For more information, refer to
[docs/details.md](docs/details.md).

Write all technical documentation in Simplified Technical English. Follow docs/STYLE.md.

## The contributor agreement

D-PBX is offered under the AGPL-3.0 and, by the D-Modem Authors, under
commercial licenses ([COMMERCIAL-LICENSE.md](COMMERCIAL-LICENSE.md)).
For contributions to be part of both, each one comes with this
agreement.  By submitting a contribution (a pull request, a patch or
any other code or text meant for inclusion), you agree that:

1. The contribution is your own original work, or you otherwise have
   the right to submit it under these terms, and to your knowledge it
   infringes no one's rights.  If your employer has rights in what you
   create, you have its permission to contribute, or it has waived those
   rights.
2. You assign to D-Modem all copyright in your contribution, worldwide,
   for the whole term of those rights.  "D-Modem" here is the D-Modem
   organization (<https://github.com/D-Modem>), whose rights its owner,
   Neo-Desktop, holds on its behalf; the "D-Modem Authors" in the
   project's copyright notices are D-Modem in this sense.  Where a right
   can't be assigned (moral rights, for example), you waive it, or where
   it can't be waived, you agree not to assert it against D-Modem or
   those who receive the project from it.  If the assignment is not
   effective anywhere, you instead grant D-Modem there an exclusive,
   perpetual, worldwide, no-charge, royalty-free, irrevocable license to
   do anything the copyright holder could do with your contribution,
   including licensing it to others.
3. D-Modem may license your contribution, and works based on it, under
   the AGPL-3.0 and under any other terms, commercial licenses included.
   It licenses your contribution back to you: a perpetual, worldwide,
   non-exclusive, no-charge, royalty-free, irrevocable license to use,
   copy, modify, publicly display and perform, sublicense and distribute
   it, on any terms.
4. You grant D-Modem, and those who receive the project from it, a
   perpetual, worldwide, non-exclusive, no-charge, royalty-free,
   irrevocable license under any patent claims of yours that your
   contribution would infringe, to make, use, sell and otherwise
   transfer it as part of the project.
5. Your contribution is provided "as is", without warranties or
   conditions of any kind.

Add this line to each commit (`git commit -s` adds it):

    Signed-off-by: Your Name <your@email>

The line tells that you agree to the terms above for that commit. We cannot
merge a contribution without it.

A check on each pull request looks for this line on each commit. The email
in the line must be the email of the commit author. If the line is not
there, add it:

1. Run `git rebase --signoff main`. For only the last commit, run
   `git commit --amend -s`.
2. Force-push the branch.

The check does not look at pull requests from the D-Modem Authors (the
owner of the repository and the members of the D-Modem organization).
