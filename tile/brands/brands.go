// Package brands holds logo icons for tile. They are kept out of the core
// set because they are trademarks of their owners: use them to name the
// thing they stand for, as on a VM key.
//
// Arch Linux, Android and Windows come from Simple Icons (CC0,
// simpleicons.org); Windows is the Windows 11 mark from simple-icons v12,
// the last release that had it. Zeetim is the "z" mark of the company logo.
package brands

import "github.com/nebuloss/pupitre/tile"

var (
	Arch    = must("arch", 24, archPath)
	Android = must("android", 24, androidPath)
	Windows = must("windows", 24, windowsPath)
	Zeetim  = must("zeetim", 46.6, zeetimPath)
)

// All lists the brand icons by name.
var All = map[string]*tile.Icon{
	"arch":    Arch,
	"android": Android,
	"windows": Windows,
	"zeetim":  Zeetim,
}

// Register adds the brand icons to tile.Icons, so they can be named in
// configuration like the built-in ones.
func Register() {
	for name, ic := range All {
		tile.Icons[name] = ic
	}
}

func must(name string, view float64, d string) *tile.Icon {
	ic, err := tile.SVGIcon(name, view, d)
	if err != nil {
		panic(err)
	}
	return ic
}

const (
	archPath = "M11.39.605C10.376 3.092 9.764 4.72 8.635 7.132c.693.734 1.543 1.589 2.923 2.554-1.484-.61-2.496-1.224-3.252-1.86C6.86 10.842 4.596 15.138 0 23.395c3.612-2.085 6.412-3.37 9.021-3.862a6.61 6.61 0 01-.171-1.547l.003-.115c.058-2.315 1.261-4.095 2.687-3.973 1.426.12 2.534 2.096 2.478 4.409a6.52 6.52 0 01-.146 1.243c2.58.505 5.352 1.787 8.914 3.844-.702-1.293-1.33-2.459-1.929-3.57-.943-.73-1.926-1.682-3.933-2.713 1.38.359 2.367.772 3.137 1.234-6.09-11.334-6.582-12.84-8.67-17.74z"

	androidPath = "M18.4395 5.5586c-.675 1.1664-1.352 2.3318-2.0274 3.498-.0366-.0155-.0742-.0286-.1113-.043-1.8249-.6957-3.484-.8-4.42-.787-1.8551.0185-3.3544.4643-4.2597.8203-.084-.1494-1.7526-3.021-2.0215-3.4864a1.1451 1.1451 0 0 0-.1406-.1914c-.3312-.364-.9054-.4859-1.379-.203-.475.282-.7136.9361-.3886 1.5019 1.9466 3.3696-.0966-.2158 1.9473 3.3593.0172.031-.4946.2642-1.3926 1.0177C2.8987 12.176.452 14.772 0 18.9902h24c-.119-1.1108-.3686-2.099-.7461-3.0683-.7438-1.9118-1.8435-3.2928-2.7402-4.1836a12.1048 12.1048 0 0 0-2.1309-1.6875c.6594-1.122 1.312-2.2559 1.9649-3.3848.2077-.3615.1886-.7956-.0079-1.1191a1.1001 1.1001 0 0 0-.8515-.5332c-.5225-.0536-.9392.3128-1.0488.5449zm-.0391 8.461c.3944.5926.324 1.3306-.1563 1.6503-.4799.3197-1.188.0985-1.582-.4941-.3944-.5927-.324-1.3307.1563-1.6504.4727-.315 1.1812-.1086 1.582.4941zM7.207 13.5273c.4803.3197.5506 1.0577.1563 1.6504-.394.5926-1.1038.8138-1.584.4941-.48-.3197-.5503-1.0577-.1563-1.6504.4008-.6021 1.1087-.8106 1.584-.4941z"

	windowsPath = "M0,0H11.377V11.372H0ZM12.623,0H24V11.372H12.623ZM0,12.623H11.377V24H0Zm12.623,0H24V24H12.623"

	zeetimPath = "M25.75,25.84l-3.44,3.73h13.75s.56,0,1.12-.09c5.49-1.16,9.62-6.01,9.62-11.84v-5.51c0-6.7-5.43-12.13-12.13-12.13H12.12C5.42,0,0,5.43,0,12.13v21.34c0,6.6,5.27,11.95,11.83,12.11h23.13c5.55-.13,10.16-3.99,11.45-9.16H14.5c-1.36,0-2.58-.8-3.13-2.05-.55-1.25-.3-2.69.62-3.69l10.65-11.55,3.11-3.37h-12.64c-1.89,0-3.43-1.53-3.43-3.42s1.53-3.42,3.43-3.42h20.45c1.36,0,2.58.8,3.13,2.05.55,1.25.31,2.69-.61,3.69l-10.32,11.19Z"
)
