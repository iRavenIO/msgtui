#!/bin/sh
# Removes msgtui's iMessage bridge from this Mac: the login item, the program,
# its token and log, and the files it kept for sending.
launchctl bootout "gui/$(id -u)" ~/Library/LaunchAgents/io.iraven.msgtui.bridge.plist 2>/dev/null
rm -f ~/Library/LaunchAgents/io.iraven.msgtui.bridge.plist
rm -rf ~/Library/Application\ Support/msgtui ~/Pictures/msgtui
echo "Removed. In System Settings > Privacy & Security > Full Disk Access, remove 'msgtui' if it is listed."
