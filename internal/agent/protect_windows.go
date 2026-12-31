package agent

import (
	"strings"

	"golang.org/x/sys/windows"
)

// protect limits a directory and everything inside it to the agent's own account, the system, and administrators. It
// replaces permissions inherited from the parent, which often include every user of the machine.
func protect(directory string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()

	if err != nil {
		return err
	}

	const inherited = "(A;OICI;FA;;;"

	text := "D:P" + inherited + user.User.Sid.String() + ")" + inherited + "SY)" + inherited + "BA)"
	wanted, err := windows.SecurityDescriptorFromString(text)

	if err != nil {
		return err
	}

	const access = windows.DACL_SECURITY_INFORMATION

	current, err := windows.GetNamedSecurityInfo(directory, windows.SE_FILE_OBJECT, access)

	if err != nil {
		return err
	}

	// Setting the list again would visit every file of every instance.
	if strings.Replace(current.String(), "D:PAI", "D:P", 1) == wanted.String() {
		return nil
	}

	list, _, err := wanted.DACL()

	if err != nil {
		return err
	}

	return windows.SetNamedSecurityInfo(
		directory,
		windows.SE_FILE_OBJECT,
		access|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil,
		nil,
		list,
		nil,
	)
}
