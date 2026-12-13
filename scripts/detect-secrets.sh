#!/bin/sh
# Looks for credentials in the given files, or in every tracked file.
# The rules are in internal/devtools/detectsecrets.
exec go run ./internal/devtools/detectsecrets "$@"
