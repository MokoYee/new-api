package billingexpr

import (
	"fmt"
	"math"
	"strings"

	"github.com/expr-lang/expr/ast"
	"github.com/expr-lang/expr/parser"
)

// IsExplicitZeroCostTier 只认可完整计价分支中可静态证明的免费档位。
// WARNING: 用量为零不等于单价为零；重复档位名及无法确认的组合保持预扣。
func IsExplicitZeroCostTier(exprString, matchedTier string) bool {
	matchedTier = strings.TrimSpace(matchedTier)
	if matchedTier == "" {
		return false
	}
	exprString = strings.TrimSpace(exprString)
	if _, err := CompileFromCache(exprString); err != nil {
		return false
	}
	// 使用优化前的树保留所有同名档位，复用单一计价分支规则，避免把
	// “按量收费 + 免费附加项”中的附加项误判为整笔任务免费。
	_, body := ParseExprVersion(exprString)
	tree, err := parser.Parse(body)
	if err != nil || validateFixedPricingTree(tree.Node) != nil {
		return false
	}
	var price ast.Node
	count := 0
	ast.Find(tree.Node, func(node ast.Node) bool {
		call, ok := node.(*ast.CallNode)
		if !ok || len(call.Arguments) != 2 {
			return false
		}
		callee, ok := call.Callee.(*ast.IdentifierNode)
		if !ok || callee.Value != "tier" {
			return false
		}
		label, ok := call.Arguments[0].(*ast.StringNode)
		if !ok || label.Value != matchedTier {
			return false
		}
		count++
		price = call.Arguments[1]
		return false
	})
	return count == 1 && isStaticallyZero(price)
}

func isStaticallyZero(node ast.Node) bool {
	if value, ok := requestRuleNumber(node); ok {
		return value == 0
	}
	switch value := node.(type) {
	case *ast.UnaryNode:
		return value.Operator == "-" && isStaticallyZero(value.Node)
	case *ast.BinaryNode:
		leftZero := isStaticallyZero(value.Left)
		rightZero := isStaticallyZero(value.Right)
		switch value.Operator {
		case "+", "-":
			return leftZero && rightZero
		case "*":
			return leftZero || rightZero
		case "/":
			denominator, literal := requestRuleNumber(value.Right)
			return leftZero && literal && denominator != 0 && !math.IsNaN(denominator) && !math.IsInf(denominator, 0)
		default:
			return false
		}
	case *ast.CallNode:
		callee, ok := value.Callee.(*ast.IdentifierNode)
		return ok && callee.Value == "fixed" && len(value.Arguments) == 1 && isStaticallyZero(value.Arguments[0])
	case *ast.ConditionalNode:
		return isStaticallyZero(value.Exp1) && isStaticallyZero(value.Exp2)
	default:
		return false
	}
}

// MatchedTierTokenPrices 表示表达式中某个已命中档位的 Token 单价。
// HasInputPrice/HasOutputPrice 用于区分“未配置”与合法的零价格。
type MatchedTierTokenPrices struct {
	InputPrice     float64
	OutputPrice    float64
	HasInputPrice  bool
	HasOutputPrice bool
}

// ExtractMatchedTierTokenPrices 从冻结的计费表达式中提取已命中档位的输入、输出单价。
// 该函数只接受平台生成的线性价格项；无法可靠解析时返回错误，避免展示猜测价格。
func ExtractMatchedTierTokenPrices(exprString, matchedTier string) (MatchedTierTokenPrices, error) {
	matchedTier = strings.TrimSpace(matchedTier)
	if matchedTier == "" {
		return MatchedTierTokenPrices{}, fmt.Errorf("matched tier is empty")
	}

	program, err := CompileFromCache(strings.TrimSpace(exprString))
	if err != nil {
		return MatchedTierTokenPrices{}, fmt.Errorf("compile billing expression: %w", err)
	}

	var matchedValue ast.Node
	matchCount := 0
	ast.Find(program.Node(), func(node ast.Node) bool {
		call, ok := node.(*ast.CallNode)
		if !ok || len(call.Arguments) != 2 {
			return false
		}
		callee, ok := call.Callee.(*ast.IdentifierNode)
		if !ok || callee.Value != "tier" {
			return false
		}
		label, ok := call.Arguments[0].(*ast.StringNode)
		if !ok || label.Value != matchedTier {
			return false
		}
		matchCount++
		matchedValue = call.Arguments[1]
		return false
	})

	if matchCount != 1 {
		return MatchedTierTokenPrices{}, fmt.Errorf("matched tier %q occurs %d times", matchedTier, matchCount)
	}

	prices := parseLinearTokenPrices(matchedValue)
	if !prices.valid || (!prices.hasInput && !prices.hasOutput) {
		return MatchedTierTokenPrices{}, fmt.Errorf("matched tier %q has no supported token prices", matchedTier)
	}
	if math.IsNaN(prices.input) || math.IsInf(prices.input, 0) ||
		math.IsNaN(prices.output) || math.IsInf(prices.output, 0) {
		return MatchedTierTokenPrices{}, fmt.Errorf("matched tier %q contains a non-finite price", matchedTier)
	}
	if prices.input < 0 || prices.output < 0 {
		return MatchedTierTokenPrices{}, fmt.Errorf("matched tier %q contains a negative price", matchedTier)
	}

	return MatchedTierTokenPrices{
		InputPrice:     prices.input,
		OutputPrice:    prices.output,
		HasInputPrice:  prices.hasInput,
		HasOutputPrice: prices.hasOutput,
	}, nil
}

type linearTokenPrices struct {
	constant  float64
	input     float64
	output    float64
	hasInput  bool
	hasOutput bool
	hasSymbol bool
	valid     bool
}

func parseLinearTokenPrices(node ast.Node) linearTokenPrices {
	switch value := node.(type) {
	case *ast.IntegerNode:
		return linearTokenPrices{constant: float64(value.Value), valid: true}
	case *ast.FloatNode:
		return linearTokenPrices{constant: value.Value, valid: true}
	case *ast.ConstantNode:
		switch number := value.Value.(type) {
		case int:
			return linearTokenPrices{constant: float64(number), valid: true}
		case int64:
			return linearTokenPrices{constant: float64(number), valid: true}
		case float64:
			return linearTokenPrices{constant: number, valid: true}
		}
	case *ast.IdentifierNode:
		prices := linearTokenPrices{hasSymbol: true, valid: true}
		switch value.Value {
		case "p":
			prices.input = 1
			prices.hasInput = true
		case "c":
			prices.output = 1
			prices.hasOutput = true
		}
		return prices
	case *ast.UnaryNode:
		prices := parseLinearTokenPrices(value.Node)
		if !prices.valid || value.Operator != "-" {
			return linearTokenPrices{}
		}
		return scaleLinearTokenPrices(prices, -1)
	case *ast.BinaryNode:
		left := parseLinearTokenPrices(value.Left)
		right := parseLinearTokenPrices(value.Right)
		if !left.valid || !right.valid {
			return linearTokenPrices{}
		}
		switch value.Operator {
		case "+":
			return combineLinearTokenPrices(left, right, 1)
		case "-":
			return combineLinearTokenPrices(left, right, -1)
		case "*":
			if !left.hasSymbol {
				return scaleLinearTokenPrices(right, left.constant)
			}
			if !right.hasSymbol {
				return scaleLinearTokenPrices(left, right.constant)
			}
		case "/":
			if !right.hasSymbol && right.constant != 0 {
				return scaleLinearTokenPrices(left, 1/right.constant)
			}
		}
	}
	return linearTokenPrices{}
}

func combineLinearTokenPrices(left, right linearTokenPrices, rightScale float64) linearTokenPrices {
	return linearTokenPrices{
		constant:  left.constant + right.constant*rightScale,
		input:     left.input + right.input*rightScale,
		output:    left.output + right.output*rightScale,
		hasInput:  left.hasInput || right.hasInput,
		hasOutput: left.hasOutput || right.hasOutput,
		hasSymbol: left.hasSymbol || right.hasSymbol,
		valid:     true,
	}
}

func scaleLinearTokenPrices(prices linearTokenPrices, scale float64) linearTokenPrices {
	prices.constant *= scale
	prices.input *= scale
	prices.output *= scale
	return prices
}
