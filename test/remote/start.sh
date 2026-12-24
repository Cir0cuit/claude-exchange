#!/bin/sh
# Starts sshd without the things named as arguments: norsync, nosftp. "fish"
# makes fish the login shell.
set -e
{
	echo "HostKey /etc/ssh/host_key"
	echo "PasswordAuthentication no"
	echo "Banner /etc/issue"
	# The tests with a wrong key come from the same address as all the others.
	echo "PerSourcePenalties no"
	echo "MaxStartups 100"
} >/etc/ssh/test_config
sftp="Subsystem sftp internal-sftp"
for what; do
	case $what in
	norsync) rm -f /usr/bin/rsync ;;
	nosftp) sftp= ;;
	fish) sed -i '/^alex:/s|[^:]*$|/usr/bin/fish|' /etc/passwd ;;
	esac
done
echo "$sftp" >>/etc/ssh/test_config
exec /usr/sbin/sshd -D -e -f /etc/ssh/test_config
