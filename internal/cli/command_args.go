package cli

// commandArgs collects command controls and positional filenames alongside the
// existing rendering aggregate. Defaults stay in the runners and render converter.
type commandArgs struct {
	CommandRenderArgs
	in, out, format, outDir *string
	concurrency             *int
	continueOnError, dryRun *bool
	inputs                  []string
}

func resolveCommandArgs(options ...any) (commandArgs, error) {
	var args commandArgs
	for _, option := range options {
		switch v := option.(type) {
		case string:
			args.inputs = append(args.inputs, v)
		case In:
			value := string(v)
			args.in = &value
		case Out:
			value := string(v)
			args.out = &value
		case Format:
			value := string(v)
			args.format = &value
		case OutDir:
			value := string(v)
			args.outDir = &value
		case Concurrency:
			value := int(v)
			args.concurrency = &value
		case ContinueOnError:
			value := bool(v)
			args.continueOnError = &value
		case DryRun:
			value := bool(v)
			args.dryRun = &value
		default:
			if err := args.apply(option); err != nil {
				return commandArgs{}, err
			}
		}
	}
	return args, nil
}
