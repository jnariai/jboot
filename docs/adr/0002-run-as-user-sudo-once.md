# Run as the user, ask for sudo once at the start

jboot runs as the invoking user. Before the interface starts it asks for the sudo password once (`sudo -v`) and keeps that permission active for the whole Run, so only the commands that need root are run with `sudo`. Running the whole tool as root (`sudo jboot`) was rejected because files it creates in the user's home directory (SSH key, `~/.zshrc`, plugins, `~/.local/bin` binaries) would end up owned by root. Prompting inside each Step was rejected because it would break into the interface mid-Run.
