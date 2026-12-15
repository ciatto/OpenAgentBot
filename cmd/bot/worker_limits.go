package main

func (a *application) workerConcurrency() int {
	if a.cfg.workerConcurrency < 1 || a.cfg.workerConcurrency > 16 {
		return 2
	}
	return a.cfg.workerConcurrency
}

func (a *application) workspaceConcurrency() int {
	if a.cfg.workspaceConcurrency < 1 || a.cfg.workspaceConcurrency > 8 {
		return 2
	}
	return a.cfg.workspaceConcurrency
}
