module github.com/Cir0cuit/claude-exchange

go 1.27

// Windows junctions (mklink /J) are followed like symlinks again: they are
// the usual way to link skill folders or move the Claude dir without admin
// rights, and Go 1.23+ otherwise reports them as irregular files.
godebug (
	winsymlink=0
	winreadlinkvolume=0
)
