package firmware

const sdR1 = 2<<16 | 1<<19 | 1<<20

// CMD55 must acknowledge APP_CMD before index 6 can mean SET_BUS_WIDTH.
func selectWideBus(rca uint32, command func(uint32, uint32, uint32) (uint32, bool)) bool {
	const errorsR1 = 0xfff9a008
	r, ok := command(55, rca, sdR1)
	if !ok || r&errorsR1 != 0 || r&(1<<5) == 0 {
		return false
	}
	r, ok = command(6, 2, sdR1)
	return ok && r&errorsR1 == 0
}
