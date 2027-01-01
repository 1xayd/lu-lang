# Uploading Lu to GitHub and Letting an Agent Update It

**Current status:** this checkout is already a git repository, published at
https://github.com/1xayd/lu-lang (public, default branch `main`). Git and
GitHub CLI are installed on this machine (Git is in
`C:\Program Files\Git\cmd`, GitHub CLI in `C:\Program Files\GitHub CLI`), and
`gh` is authenticated as `1xayd`. Open a new terminal so both are on `PATH`.

The steps below are kept for a fresh machine or a new checkout.

## 1. Install Git and GitHub CLI (Windows)

Open a new PowerShell window:

```powershell
winget install --id Git.Git -e --source winget
winget install --id GitHub.cli -e --source winget
```

Close and reopen the terminal, then verify:

```powershell
git --version
gh --version
```

Alternative downloads:
- Git for Windows: https://git-scm.com/download/win
- GitHub CLI: https://cli.github.com/

## 2. Sign in to GitHub

```powershell
gh auth login
```

Choose:
- GitHub.com
- HTTPS
- Authenticate Git with GitHub credentials: **Yes**
- Login with a web browser (or paste a token)

Verify:

```powershell
gh auth status
```

The credentials are stored by `gh`/Git Credential Manager for your Windows
user. Any future agent session running in this environment can then push to
your repositories without you re-entering anything.

## 3. Create the first commit and push

```powershell
cd F:\Разное\lu
git init
git branch -M main
git add .
git status          # check that only sources/docs/tests/bench sources are staged; .exe files are ignored
git commit -m "Initial commit: Lu language compiler, GC, runtime, docs, benchmarks"
```

Create the GitHub repository and push in one command:

```powershell
gh repo create lu-lang --private --source=. --remote=origin --push
```

Or create the repo manually on https://github.com/new (empty, no README) and
push:

```powershell
git remote add origin https://github.com/<YOUR_USER>/lu-lang.git
git push -u origin main
```

If you want it public, replace `--private` with `--public`.

## 4. How the agent updates it in future sessions

Once the repository is linked (`git remote -v` shows `origin`) and `gh auth
status` is logged in, future instructions can simply be:

> Pull latest, implement X, run tests, commit and push.

The agent will typically run:

```powershell
git pull --rebase origin main
# ... edit code ...
$go = 'C:\Users\1xayd1\go\pkg\mod\golang.org\toolchain@v0.0.1-go1.25.4.windows-amd64\bin\go.exe'
& $go test ./...
& $go build -o lucc.exe .
git add -A
git commit -m "Describe the change"
git push origin main
```

If the agent runs on a different machine (or a fresh checkout), do:

```powershell
gh repo clone <YOUR_USER>/lu-lang
cd lu-lang
gh auth status
```

or clone over HTTPS and authenticate with `gh auth login` / Git Credential
Manager. Without authenticated git on the machine where the agent runs, it
cannot push to your account. Never paste a personal access token into a chat
or commit it into the repo.

## 5. Optional: fine-grained token instead of `gh auth login`

If browser login is not possible, create a fine-grained PAT on GitHub:
Settings → Developer settings → Fine-grained tokens, scoped to the repository
with **Contents: Read and write**. Then either:
- sign in with `gh auth login --with-token < token.txt`, or
- use HTTPS remote with Git Credential Manager and enter the token as the
  password.

## 6. What gets uploaded

`.gitignore` excludes:
- `*.exe`, `*.exe~`, `*.out`, `*.dll`, `*.so`, `*.o`, `*.obj`, `*.pdb`
- `*.lubc`
- `/lucc`, `/lucc.exe`
- temporary `lu_tmp_io_test.txt` files

So the repository contains source code, docs, tests, benchmark source files,
`go.mod`, and `README.md`, but not compiled binaries or local junk.

## 7. Recommended repository settings

- **Default branch:** `main`
- **Visibility:** private initially; switch to public when ready
- **README:** already present
- **License:** add one if you plan to share publicly (the repo currently has
  no license file)
- **CI (optional):** you can later ask the agent to add a GitHub Actions
  workflow that installs Go 1.25 and runs `go test ./...` on Ubuntu; note
  native compilation there uses `gcc`, which is available on GitHub-hosted
  Ubuntu runners.

## 8. Keeping local and remote in sync

Before asking for changes on a machine that may be behind:

```powershell
git pull --rebase origin main
```

After changes are verified:

```powershell
git add -A
git commit -m "Short description"
git push origin main
```

To inspect what would be committed without changing anything:

```powershell
git status --short
git diff
```
